package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/net/publicsuffix"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/pdns"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

// DNS zones and records (PLAN P3-D1, P3-D2, Phase 3 step 1). The rows are
// the source of truth; every change rewrites the zone in PowerDNS inside the
// same transaction, so a change PowerDNS refuses is not stored.

// Limits per account and per zone.
const (
	MaxDNSZonesPerAccount = 100
	MaxDNSRecordsPerZone  = 1000
)

type dnsZoneBody struct {
	ID        uuid.UUID `json:"id"`
	AccountID uuid.UUID `json:"account_id"`
	Name      string    `json:"name" example:"example.com"`
	Records   int       `json:"records" doc:"How many records the zone has (besides SOA and NS)"`
	DNSSEC    bool      `json:"dnssec" doc:"Whether the zone is signed"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type dnsRecordBody struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name" example:"www" doc:"Relative to the zone; @ is the zone itself"`
	Type     string    `json:"type" enum:"A,AAAA,CNAME,MX,TXT,SRV,CAA,NS"`
	Content  string    `json:"content" example:"203.0.113.7" doc:"Host names end with a dot; TXT is the text itself, unquoted"`
	TTL      int       `json:"ttl" example:"3600"`
	Priority *int      `json:"priority,omitempty" doc:"MX and SRV only"`
}

type dnsZoneDetail struct {
	Zone        dnsZoneBody     `json:"zone"`
	Records     []dnsRecordBody `json:"records"`
	Nameservers []string        `json:"nameservers" doc:"Give these to the domain's registrar"`
	Limit       int             `json:"limit" doc:"How many records the zone may have"`
	Keys        *dnsKeysBody    `json:"keys,omitempty" doc:"For a signed zone: what to give the registrar"`
}

type dnsKeysBody struct {
	DS          []string `json:"ds" doc:"DS records (SHA-256), as most registrars ask for them"`
	DNSKEY      []string `json:"dnskey" doc:"The key-signing keys, for registrars that ask for keys instead"`
	Unavailable bool     `json:"unavailable" doc:"PowerDNS could not be asked; try again later"`
}

type dnsRecordIn struct {
	Name     string `json:"name" maxLength:"253" example:"www" doc:"@ (or empty) for the zone itself, a relative name, or a name inside the zone"`
	Type     string `json:"type" enum:"A,AAAA,CNAME,MX,TXT,SRV,CAA,NS"`
	Content  string `json:"content" minLength:"1" maxLength:"4096" example:"203.0.113.7" doc:"MX, CNAME, NS: a host name (a single label is inside the zone, @ is the zone); SRV: weight port target; CAA: flags tag \"value\""`
	TTL      int    `json:"ttl,omitempty" minimum:"0" maximum:"86400" doc:"60 to 86400 seconds; default 3600"`
	Priority *int   `json:"priority,omitempty" minimum:"0" maximum:"65535" doc:"Required for MX and SRV, refused for the others"`
}

func toDNSRecord(r sqlc.DnsRecord) dnsRecordBody {
	b := dnsRecordBody{ID: r.ID, Name: r.Name, Type: r.Type, Content: r.Content, TTL: int(r.Ttl)}
	if r.Priority != nil {
		p := int(*r.Priority)
		b.Priority = &p
	}
	return b
}

func (s *Server) dnsNameservers() []string {
	if s.DNS == nil {
		return []string{}
	}
	out := make([]string, 0, len(s.DNS.NS))
	for _, n := range s.DNS.NS {
		out = append(out, strings.TrimSuffix(n, "."))
	}
	return out
}

// dnsAccount loads the account for a DNS call, as for cron jobs.
func (s *Server) dnsAccount(ctx context.Context, id uuid.UUID, write bool) (sqlc.HostingAccount, error) {
	p, err := s.active(ctx)
	if err != nil {
		return sqlc.HostingAccount{}, err
	}
	action := authz.DNSRead
	if write {
		action = authz.DNSWrite
	}
	a, _, err := s.loadAccountFor(ctx, id, action)
	if err != nil {
		return a, err
	}
	if a.Status == jobs.AccountDeleting || a.DesiredStatus == jobs.DesireDeleted {
		return a, apiErr(http.StatusConflict, "account_deleting")
	}
	if write {
		if s.DNS == nil {
			return a, apiErr(http.StatusServiceUnavailable, "dns_off")
		}
		if a.Status == jobs.AccountSuspended || a.DesiredStatus == jobs.DesireSuspended {
			return a, apiErr(http.StatusConflict, "account_suspended")
		}
		if err := s.limit(ctx, ratelimit.DNSPerUser, p.UserID.String()); err != nil {
			return a, err
		}
	}
	return a, nil
}

func (s *Server) loadDNSZoneFor(ctx context.Context, id uuid.UUID, write bool) (sqlc.DnsZone, sqlc.HostingAccount, error) {
	if _, err := s.active(ctx); err != nil {
		return sqlc.DnsZone{}, sqlc.HostingAccount{}, err
	}
	z, err := s.Q.GetDNSZone(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return z, sqlc.HostingAccount{}, errNotFound()
	} else if err != nil {
		return z, sqlc.HostingAccount{}, errInternal()
	}
	a, err := s.dnsAccount(ctx, z.AccountID, write)
	return z, a, err
}

// rrsets groups a zone's rows into PowerDNS RRsets. Records of one name and
// type share a TTL in DNS; the set takes the lowest.
func rrsets(zone string, rows []sqlc.DnsRecord) []pdns.RRSet {
	idx := map[string]int{}
	var out []pdns.RRSet
	for _, row := range rows {
		r := validate.DNSRecord{Name: row.Name, Type: row.Type, Content: row.Content, TTL: int(row.Ttl)}
		if row.Priority != nil {
			p := int(*row.Priority)
			r.Priority = &p
		}
		key := r.FQDN(zone) + "/" + r.Type
		i, ok := idx[key]
		if !ok {
			idx[key] = len(out)
			out = append(out, pdns.RRSet{Name: r.FQDN(zone), Type: r.Type, TTL: r.TTL})
			i = len(out) - 1
		}
		out[i].TTL = min(out[i].TTL, r.TTL)
		out[i].Records = append(out[i].Records, pdns.Record{Content: r.PDNSContent()})
	}
	return out
}

// dnsTx runs fn in a transaction, then writes the zone to PowerDNS from the
// rows as they now are; if PowerDNS refuses, nothing is stored.
func (s *Server) dnsTx(ctx context.Context, fn func(q *sqlc.Queries) (sqlc.DnsZone, error)) error {
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := s.Q.WithTx(tx)
		z, err := fn(q)
		if err != nil {
			return err
		}
		rows, err := q.ListDNSRecords(ctx, z.ID)
		if err != nil {
			return err
		}
		if err := s.DNS.Sync(ctx, z.Name, rrsets(z.Name, rows), z.Dnssec); err != nil {
			s.Log.Warn("dns.sync", "zone", z.Name, "err", err)
			return apiErr(http.StatusBadGateway, "dns_unavailable")
		}
		return q.TouchDNSZone(ctx, z.ID)
	})
	return s.dnsErr("dns.change", err)
}

func (s *Server) dnsErr(what string, err error) error {
	var he huma.StatusError
	switch {
	case err == nil || errors.As(err, &he):
		return err
	case errors.Is(err, pgx.ErrNoRows):
		return errNotFound()
	case isUniqueViolation(err):
		return apiErr(http.StatusConflict, "dns_duplicate")
	}
	s.Log.Error(what, "err", err)
	return errInternal()
}

var dnsInputErr = map[error]string{
	validate.ErrDNSName: "invalid_dns_name", validate.ErrDNSType: "invalid_dns_type",
	validate.ErrDNSContent: "invalid_dns_content", validate.ErrDNSTTL: "invalid_dns_ttl",
	validate.ErrDNSPrio: "invalid_dns_priority", validate.ErrDNSApex: "dns_not_at_apex",
}

func checkDNSInput(zone string, in dnsRecordIn) (validate.DNSRecord, error) {
	r, err := validate.CheckDNSRecord(zone, in.Name, in.Type, in.Content, in.TTL, in.Priority)
	for e, code := range dnsInputErr {
		if errors.Is(err, e) {
			return r, apiErr(http.StatusUnprocessableEntity, code)
		}
	}
	if err != nil {
		return r, apiErr(http.StatusUnprocessableEntity, "invalid_dns_content")
	}
	return r, nil
}

// checkCNAME keeps a CNAME alone at its name (RFC 1034 §3.6.2).
func checkCNAME(rows []sqlc.DnsRecord, r validate.DNSRecord, self uuid.UUID) error {
	for _, o := range rows {
		if o.ID == self || o.Name != r.Name {
			continue
		}
		if r.Type == "CNAME" || o.Type == "CNAME" {
			return apiErr(http.StatusConflict, "dns_cname_conflict")
		}
	}
	return nil
}

func priority32(p *int) *int32 {
	if p == nil {
		return nil
	}
	v := int32(*p) // #nosec G115 -- checked to be 0..65535
	return &v
}

// checkZoneName refuses public suffixes (co.uk) and the panel's own names.
func (s *Server) checkZoneName(name string) (string, error) {
	n, err := validate.Domain(name)
	if err != nil {
		return "", apiErr(http.StatusUnprocessableEntity, "invalid_domain")
	}
	if _, err := publicsuffix.EffectiveTLDPlusOne(n); err != nil { // n is itself a public suffix
		return "", apiErr(http.StatusUnprocessableEntity, "dns_public_suffix")
	}
	reserved := s.dnsNameservers()
	if s.Cfg != nil {
		reserved = append(reserved, s.Cfg.PublicURL.Hostname())
		if s.Cfg.MailHostname != "" {
			reserved = append(reserved, s.Cfg.MailHostname)
		}
	}
	for _, h := range reserved {
		if h == n || strings.HasSuffix(h, "."+n) {
			return "", apiErr(http.StatusConflict, "dns_zone_reserved")
		}
	}
	return n, nil
}

func (s *Server) auditDNS(ctx context.Context, action, targetType, id string, meta map[string]any, err error) {
	result := audit.Success
	if err != nil {
		var he huma.StatusError
		if !errors.As(err, &he) {
			return
		}
		result = audit.Error
		meta["error"] = he.Error()
	}
	_ = s.Audit.Write(ctx, audit.Entry{Action: action, TargetType: targetType, TargetID: id, Result: result, Metadata: meta})
}

func (s *Server) dnsDetail(ctx context.Context, z sqlc.DnsZone) (*dnsZoneDetail, error) {
	rows, err := s.Q.ListDNSRecords(ctx, z.ID)
	if err != nil {
		return nil, errInternal()
	}
	d := &dnsZoneDetail{
		Zone:    dnsZoneBody{ID: z.ID, AccountID: z.AccountID, Name: z.Name, Records: len(rows), DNSSEC: z.Dnssec, CreatedAt: z.CreatedAt, UpdatedAt: z.UpdatedAt},
		Records: make([]dnsRecordBody, 0, len(rows)), Nameservers: s.dnsNameservers(), Limit: MaxDNSRecordsPerZone,
	}
	for _, r := range rows {
		d.Records = append(d.Records, toDNSRecord(r))
	}
	if z.Dnssec {
		d.Keys = &dnsKeysBody{DS: []string{}, DNSKEY: []string{}}
		if s.DNS == nil {
			d.Keys.Unavailable = true
		} else if k, err := s.DNS.Keys(ctx, z.Name); err != nil {
			s.Log.Warn("dns.keys", "zone", z.Name, "err", err)
			d.Keys.Unavailable = true
		} else {
			d.Keys.DS, d.Keys.DNSKEY = k.DS, k.DNSKEY
		}
	}
	return d, nil
}

func (s *Server) registerDNS() {
	tags := []string{"dns"}
	type accountIn struct {
		AccountID uuid.UUID `path:"id"`
	}
	type idIn struct {
		ID uuid.UUID `path:"id"`
	}
	type detailOut struct{ Body *dnsZoneDetail }

	type listOut struct {
		Body struct {
			Enabled     bool          `json:"enabled" doc:"Whether this server hosts DNS"`
			Items       []dnsZoneBody `json:"items"`
			Limit       int           `json:"limit"`
			Nameservers []string      `json:"nameservers"`
			ServerIPs   []string      `json:"server_ips" doc:"New zones point their name and www here"`
		}
	}
	huma.Register(s.api, op("listDNSZones", http.MethodGet, "/api/v1/accounts/{id}/dns/zones", "List a hosting account's DNS zones", tags, false),
		func(ctx context.Context, in *accountIn) (*listOut, error) {
			a, err := s.dnsAccount(ctx, in.AccountID, false)
			if err != nil {
				return nil, err
			}
			rows, err := s.Q.ListDNSZones(ctx, a.ID)
			if err != nil {
				return nil, errInternal()
			}
			o := &listOut{}
			o.Body.Enabled, o.Body.Limit, o.Body.Nameservers = s.DNS != nil, MaxDNSZonesPerAccount, s.dnsNameservers()
			o.Body.Items, o.Body.ServerIPs = make([]dnsZoneBody, 0, len(rows)), []string{}
			for _, z := range rows {
				o.Body.Items = append(o.Body.Items, dnsZoneBody{ID: z.ID, AccountID: z.AccountID, Name: z.Name, Records: int(z.Records), DNSSEC: z.Dnssec, CreatedAt: z.CreatedAt, UpdatedAt: z.UpdatedAt})
			}
			if s.Cfg != nil {
				for _, ip := range s.Cfg.ServerIPs {
					o.Body.ServerIPs = append(o.Body.ServerIPs, ip.String())
				}
			}
			return o, nil
		})

	type createIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			Name     string `json:"name" minLength:"3" maxLength:"253" example:"example.com"`
			Defaults *bool  `json:"defaults,omitempty" doc:"Add A/AAAA records for the zone and www pointing at this server (default true)"`
		}
	}
	created := op("createDNSZone", http.MethodPost, "/api/v1/accounts/{id}/dns/zones", "Add a DNS zone to a hosting account", tags, false)
	created.DefaultStatus = http.StatusCreated
	huma.Register(s.api, created, func(ctx context.Context, in *createIn) (*detailOut, error) {
		a, err := s.dnsAccount(ctx, in.AccountID, true)
		if err != nil {
			return nil, err
		}
		name, err := s.checkZoneName(in.Body.Name)
		if err != nil {
			return nil, err
		}
		var z sqlc.DnsZone
		err = s.dnsTx(ctx, func(q *sqlc.Queries) (sqlc.DnsZone, error) {
			if _, err := q.LockHostingAccount(ctx, a.ID); err != nil {
				return z, err
			}
			if n, err := q.CountDNSZones(ctx, a.ID); err != nil {
				return z, err
			} else if n >= MaxDNSZonesPerAccount {
				return z, apiErr(http.StatusConflict, "dns_zone_limit")
			}
			if taken, err := q.DNSZoneOverlap(ctx, sqlc.DNSZoneOverlapParams{AccountID: a.ID, Name: name}); err != nil {
				return z, err
			} else if taken {
				return z, apiErr(http.StatusConflict, "dns_zone_taken")
			}
			if z, err = q.CreateDNSZone(ctx, sqlc.CreateDNSZoneParams{AccountID: a.ID, Name: name}); err != nil {
				return z, err
			}
			if in.Body.Defaults != nil && !*in.Body.Defaults || s.Cfg == nil {
				return z, nil
			}
			for _, ip := range s.Cfg.ServerIPs {
				typ := "A"
				if ip.Is6() {
					typ = "AAAA"
				}
				if ip.IsLoopback() && !s.Cfg.DevMode {
					continue
				}
				for _, n := range []string{"@", "www"} {
					if _, err := q.CreateDNSRecord(ctx, sqlc.CreateDNSRecordParams{ZoneID: z.ID, Name: n, Type: typ, Content: ip.String(), Ttl: validate.DNSDefaultTTL}); err != nil {
						return z, err
					}
				}
			}
			return z, nil
		})
		s.auditDNS(ctx, "dns.zone.create", "dns_zone", z.ID.String(), map[string]any{"account": a.Name, "zone": name}, err)
		if err != nil {
			return nil, err
		}
		d, err := s.dnsDetail(ctx, z)
		return &detailOut{Body: d}, err
	})

	huma.Register(s.api, op("getDNSZone", http.MethodGet, "/api/v1/dns/zones/{id}", "A DNS zone with its records", tags, false),
		func(ctx context.Context, in *idIn) (*detailOut, error) {
			z, _, err := s.loadDNSZoneFor(ctx, in.ID, false)
			if err != nil {
				return nil, err
			}
			d, err := s.dnsDetail(ctx, z)
			return &detailOut{Body: d}, err
		})

	huma.Register(s.api, op("deleteDNSZone", http.MethodDelete, "/api/v1/dns/zones/{id}", "Delete a DNS zone and all its records", tags, false),
		func(ctx context.Context, in *idIn) (*struct{}, error) {
			z, a, err := s.loadDNSZoneFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
				q := s.Q.WithTx(tx)
				if _, err := q.LockDNSZone(ctx, z.ID); err != nil {
					return err
				}
				if err := q.DeleteDNSZone(ctx, z.ID); err != nil {
					return err
				}
				if err := s.DNS.Delete(ctx, z.Name); err != nil {
					s.Log.Warn("dns.delete", "zone", z.Name, "err", err)
					return apiErr(http.StatusBadGateway, "dns_unavailable")
				}
				return nil
			})
			err = s.dnsErr("dns.zone.delete", err)
			s.auditDNS(ctx, "dns.zone.delete", "dns_zone", z.ID.String(), map[string]any{"account": a.Name, "zone": z.Name}, err)
			return nil, err
		})

	type recordOut struct{ Body dnsRecordBody }
	type createRecIn struct {
		ID   uuid.UUID `path:"id"`
		Body dnsRecordIn
	}
	addRec := op("createDNSRecord", http.MethodPost, "/api/v1/dns/zones/{id}/records", "Add a record to a DNS zone", tags, false)
	addRec.DefaultStatus = http.StatusCreated
	huma.Register(s.api, addRec, func(ctx context.Context, in *createRecIn) (*recordOut, error) {
		z, a, err := s.loadDNSZoneFor(ctx, in.ID, true)
		if err != nil {
			return nil, err
		}
		r, err := checkDNSInput(z.Name, in.Body)
		if err != nil {
			return nil, err
		}
		var row sqlc.DnsRecord
		err = s.dnsTx(ctx, func(q *sqlc.Queries) (sqlc.DnsZone, error) {
			if _, err := q.LockDNSZone(ctx, z.ID); err != nil {
				return z, err
			}
			rows, err := q.ListDNSRecords(ctx, z.ID)
			if err != nil {
				return z, err
			}
			if len(rows) >= MaxDNSRecordsPerZone {
				return z, apiErr(http.StatusConflict, "dns_record_limit")
			}
			if err := checkCNAME(rows, r, uuid.Nil); err != nil {
				return z, err
			}
			row, err = q.CreateDNSRecord(ctx, sqlc.CreateDNSRecordParams{ZoneID: z.ID, Name: r.Name, Type: r.Type, Content: r.Content, Ttl: int32(r.TTL), Priority: priority32(r.Priority)}) // #nosec G115 -- 60..86400
			return z, err
		})
		s.auditDNS(ctx, "dns.record.create", "dns_zone", z.ID.String(), map[string]any{"account": a.Name, "zone": z.Name, "name": r.Name, "type": r.Type, "content": r.Content}, err)
		if err != nil {
			return nil, err
		}
		return &recordOut{Body: toDNSRecord(row)}, nil
	})

	type recIn struct {
		ID       uuid.UUID `path:"id"`
		RecordID uuid.UUID `path:"record"`
	}
	type updateRecIn struct {
		ID       uuid.UUID `path:"id"`
		RecordID uuid.UUID `path:"record"`
		Body     dnsRecordIn
	}
	huma.Register(s.api, op("updateDNSRecord", http.MethodPut, "/api/v1/dns/zones/{id}/records/{record}", "Change a record of a DNS zone", tags, false),
		func(ctx context.Context, in *updateRecIn) (*recordOut, error) {
			z, a, err := s.loadDNSZoneFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			r, err := checkDNSInput(z.Name, in.Body)
			if err != nil {
				return nil, err
			}
			var row sqlc.DnsRecord
			err = s.dnsTx(ctx, func(q *sqlc.Queries) (sqlc.DnsZone, error) {
				if _, err := q.LockDNSZone(ctx, z.ID); err != nil {
					return z, err
				}
				rows, err := q.ListDNSRecords(ctx, z.ID)
				if err != nil {
					return z, err
				}
				if !slices.ContainsFunc(rows, func(o sqlc.DnsRecord) bool { return o.ID == in.RecordID }) {
					return z, errNotFound()
				}
				if err := checkCNAME(rows, r, in.RecordID); err != nil {
					return z, err
				}
				row, err = q.UpdateDNSRecord(ctx, sqlc.UpdateDNSRecordParams{ID: in.RecordID, ZoneID: z.ID, Name: r.Name, Type: r.Type, Content: r.Content, Ttl: int32(r.TTL), Priority: priority32(r.Priority)}) // #nosec G115 -- 60..86400
				return z, err
			})
			s.auditDNS(ctx, "dns.record.update", "dns_zone", z.ID.String(), map[string]any{"account": a.Name, "zone": z.Name, "record": in.RecordID.String(), "name": r.Name, "type": r.Type, "content": r.Content}, err)
			if err != nil {
				return nil, err
			}
			return &recordOut{Body: toDNSRecord(row)}, nil
		})

	huma.Register(s.api, op("deleteDNSRecord", http.MethodDelete, "/api/v1/dns/zones/{id}/records/{record}", "Delete a record from a DNS zone", tags, false),
		func(ctx context.Context, in *recIn) (*struct{}, error) {
			z, a, err := s.loadDNSZoneFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			var old sqlc.DnsRecord
			err = s.dnsTx(ctx, func(q *sqlc.Queries) (sqlc.DnsZone, error) {
				if _, err := q.LockDNSZone(ctx, z.ID); err != nil {
					return z, err
				}
				if old, err = q.GetDNSRecord(ctx, sqlc.GetDNSRecordParams{ID: in.RecordID, ZoneID: z.ID}); err != nil {
					return z, err
				}
				return z, q.DeleteDNSRecord(ctx, sqlc.DeleteDNSRecordParams{ID: in.RecordID, ZoneID: z.ID})
			})
			s.auditDNS(ctx, "dns.record.delete", "dns_zone", z.ID.String(), map[string]any{"account": a.Name, "zone": z.Name, "name": old.Name, "type": old.Type, "content": old.Content}, err)
			return nil, err
		})

	s.registerDNSSEC(tags)
	s.registerDNSImport(tags)
}
