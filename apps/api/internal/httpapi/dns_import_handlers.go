package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

// DNSSEC on or off and zone import (PLAN P3-D3, P3-D2; Phase 3 step 2).

func (s *Server) registerDNSSEC(tags []string) {
	type in struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Enabled bool `json:"enabled" doc:"Sign the zone. Turning it off while the registrar still has the DS record makes the domain fail to resolve."`
		}
	}
	type out struct{ Body *dnsZoneDetail }
	huma.Register(s.api, op("setDNSSEC", http.MethodPut, "/api/v1/dns/zones/{id}/dnssec", "Turn DNSSEC on or off for a zone", tags, false),
		func(ctx context.Context, in *in) (*out, error) {
			z, a, err := s.loadDNSZoneFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			err = s.dnsTx(ctx, func(q *sqlc.Queries) (sqlc.DnsZone, error) {
				if _, err := q.LockDNSZone(ctx, z.ID); err != nil {
					return z, err
				}
				nz, err := q.SetDNSZoneDNSSEC(ctx, sqlc.SetDNSZoneDNSSECParams{ID: z.ID, Dnssec: in.Body.Enabled})
				if err == nil {
					z = nz
				}
				return nz, err
			})
			action := "dns.dnssec.off"
			if in.Body.Enabled {
				action = "dns.dnssec.on"
			}
			s.auditDNS(ctx, action, "dns_zone", z.ID.String(), map[string]any{"account": a.Name, "zone": z.Name}, err)
			if err != nil {
				return nil, err
			}
			d, err := s.dnsDetail(ctx, z)
			return &out{Body: d}, err
		})
}

type dnsImportRecord struct {
	Line     int    `json:"line"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Content  string `json:"content"`
	TTL      int    `json:"ttl"`
	Priority *int   `json:"priority,omitempty"`
	Exists   bool   `json:"exists" doc:"The zone already has this record; it is left as it is"`
}

type dnsImportProblem struct {
	Line int    `json:"line" doc:"Line of the zone file; 0 for the file as a whole"`
	Code string `json:"code"`
}

type dnsImportResult struct {
	Records []dnsImportRecord  `json:"records"`
	Skipped []dnsImportProblem `json:"skipped" doc:"Lines left out on purpose (SOA, apex NS, other types and classes, repeats)"`
	Errors  []dnsImportProblem `json:"errors" doc:"Lines that are wrong; nothing is imported while there are any"`
	Added   int                `json:"added"`
	Removed int                `json:"removed" doc:"Records that replace would delete"`
	Total   int                `json:"total" doc:"Records the zone would have afterwards"`
}

// planImport works out what importing zf into a zone with these rows does.
func planImport(zf validate.ZoneFile, rows []sqlc.DnsRecord, replace bool) dnsImportResult {
	res := dnsImportResult{Records: []dnsImportRecord{}, Skipped: []dnsImportProblem{}, Errors: []dnsImportProblem{}}
	for _, p := range zf.Skipped {
		res.Skipped = append(res.Skipped, dnsImportProblem(p))
	}
	for _, p := range zf.Errors {
		res.Errors = append(res.Errors, dnsImportProblem(p))
	}
	key := func(name, typ, content string) string { return name + "/" + typ + "/" + content }
	have := map[string]bool{}
	for _, r := range rows {
		have[key(r.Name, r.Type, r.Content)] = true
	}
	// What the zone holds afterwards, by name: types, and the line that brought each.
	type held struct {
		typ  string
		line int // 0: an existing record
	}
	final := map[string][]held{}
	if !replace {
		for _, r := range rows {
			final[r.Name] = append(final[r.Name], held{typ: r.Type})
		}
	}
	for _, r := range zf.Records {
		exists := have[key(r.Name, r.Type, r.Content)]
		res.Records = append(res.Records, dnsImportRecord{Line: r.Line, Name: r.Name, Type: r.Type, Content: r.Content, TTL: r.TTL, Priority: r.Priority, Exists: exists && !replace})
		if exists && !replace {
			continue
		}
		res.Added++
		final[r.Name] = append(final[r.Name], held{typ: r.Type, line: r.Line})
	}
	if replace {
		in := map[string]bool{}
		for _, r := range zf.Records {
			in[key(r.Name, r.Type, r.Content)] = true
		}
		for _, r := range rows {
			if !in[key(r.Name, r.Type, r.Content)] {
				res.Removed++
			}
		}
		// Records that stay count as added again (they are deleted and re-made),
		// but the user sees only the real change.
		res.Added -= len(rows) - res.Removed
		res.Total = len(zf.Records)
	} else {
		res.Total = len(rows) + res.Added
	}
	// A CNAME must be alone at its name (RFC 1034 §3.6.2).
	for _, hs := range final {
		if len(hs) < 2 {
			continue
		}
		cname := false
		for _, h := range hs {
			cname = cname || h.typ == "CNAME"
		}
		if !cname {
			continue
		}
		for _, h := range hs {
			if h.line > 0 {
				res.Errors = append(res.Errors, dnsImportProblem{Line: h.line, Code: "dns_cname_conflict"})
				break
			}
		}
	}
	if res.Total > MaxDNSRecordsPerZone {
		res.Errors = append(res.Errors, dnsImportProblem{Line: 0, Code: "dns_record_limit"})
	}
	return res
}

func (s *Server) registerDNSImport(tags []string) {
	type in struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Text    string `json:"text" minLength:"1" maxLength:"1048576" doc:"The zone in BIND format; names without a dot are relative to the zone"`
			Replace bool   `json:"replace,omitempty" doc:"Delete the zone's records that are not in the file (default: add to them)"`
			DryRun  bool   `json:"dry_run,omitempty" doc:"Only show what would happen"`
		}
	}
	type out struct{ Body dnsImportResult }
	huma.Register(s.api, op("importDNSZone", http.MethodPost, "/api/v1/dns/zones/{id}/import", "Import records from a zone file", tags, false),
		func(ctx context.Context, in *in) (*out, error) {
			z, a, err := s.loadDNSZoneFor(ctx, in.ID, !in.Body.DryRun)
			if err != nil {
				return nil, err
			}
			zf := validate.ParseZoneFile(z.Name, in.Body.Text)
			if in.Body.DryRun {
				rows, err := s.Q.ListDNSRecords(ctx, z.ID)
				if err != nil {
					return nil, errInternal()
				}
				return &out{Body: planImport(zf, rows, in.Body.Replace)}, nil
			}
			var res dnsImportResult
			err = s.dnsTx(ctx, func(q *sqlc.Queries) (sqlc.DnsZone, error) {
				lz, err := q.LockDNSZone(ctx, z.ID)
				if err != nil {
					return z, err
				}
				rows, err := q.ListDNSRecords(ctx, z.ID)
				if err != nil {
					return lz, err
				}
				if res = planImport(zf, rows, in.Body.Replace); len(res.Errors) > 0 {
					return lz, apiErr(http.StatusUnprocessableEntity, "dns_import_invalid")
				}
				if in.Body.Replace {
					if err := q.DeleteDNSRecordsOfZone(ctx, z.ID); err != nil {
						return lz, err
					}
				}
				for _, r := range res.Records {
					if r.Exists {
						continue
					}
					if _, err := q.CreateDNSRecord(ctx, sqlc.CreateDNSRecordParams{ZoneID: z.ID, Name: r.Name, Type: r.Type, Content: r.Content, Ttl: int32(r.TTL), Priority: priority32(r.Priority)}); err != nil { // #nosec G115 -- 60..86400
						return lz, err
					}
				}
				return lz, nil
			})
			s.auditDNS(ctx, "dns.zone.import", "dns_zone", z.ID.String(), map[string]any{"account": a.Name, "zone": z.Name, "replace": in.Body.Replace, "added": res.Added, "removed": res.Removed}, err)
			if err != nil {
				return nil, err
			}
			return &out{Body: res}, nil
		})
}
