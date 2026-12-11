package httpapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

// The DNS side of a mail domain (PLAN §17): the records it needs, whether
// the world sees them, adding them to a zone on this server, and showing
// that the domain is the customer's.

// mailVerifyPrefix starts the TXT record that shows a domain is the customer's.
const mailVerifyPrefix = "orbiopanel-verify="

const mailDNSTimeout = 5 * time.Second

// MailResolver is the part of *net.Resolver the mail checks use.
type MailResolver interface {
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

func (s *Server) mailResolver() MailResolver {
	if s.MailDNS != nil {
		return s.MailDNS
	}
	return s.Cfg.Resolver()
}

type mailRecordBody struct {
	Purpose  string `json:"purpose" enum:"mx,spf,dkim,dmarc"`
	Name     string `json:"name" example:"orbio._domainkey.example.com"`
	Type     string `json:"type" enum:"MX,TXT"`
	Content  string `json:"content"`
	Priority *int   `json:"priority,omitempty"`
	Status   string `json:"status" enum:"ok,missing,different,error" doc:"What the public DNS says now"`
}

// mailRecords are the records a mail domain needs.
func (s *Server) mailRecords(d sqlc.MailDomain) []mailRecordBody {
	ten := 10
	return []mailRecordBody{
		{Purpose: "mx", Name: d.Name, Type: "MX", Content: s.Cfg.MailHostname, Priority: &ten},
		{Purpose: "spf", Name: d.Name, Type: "TXT", Content: "v=spf1 mx ~all"},
		{Purpose: "dkim", Name: d.DkimSelector + "._domainkey." + d.Name, Type: "TXT", Content: "v=DKIM1; k=rsa; p=" + d.DkimPublic},
		// Monitoring only: a stricter policy would hurt customers who also
		// send through another service. They can tighten it.
		{Purpose: "dmarc", Name: "_dmarc." + d.Name, Type: "TXT", Content: "v=DMARC1; p=none"},
	}
}

// mailTXTKind tells which of a name's TXT records serves purpose.
func mailTXTKind(purpose, txt string) bool {
	t := strings.ToLower(strings.TrimSpace(txt))
	switch purpose {
	case "spf":
		return t == "v=spf1" || strings.HasPrefix(t, "v=spf1 ")
	case "dkim":
		return strings.Contains(t, "p=")
	case "dmarc":
		return strings.HasPrefix(t, "v=dmarc1")
	}
	return false
}

// spfAllows reports whether an SPF record names this mail server (the
// domain's MX, the server's name or one of its addresses).
func (s *Server) spfAllows(txt string) bool {
	ok := []string{"mx", "a:" + s.Cfg.MailHostname}
	for _, ip := range s.Cfg.ServerIPs {
		if ip.Is4() {
			ok = append(ok, "ip4:"+ip.String())
		} else {
			ok = append(ok, "ip6:"+ip.String())
		}
	}
	for _, f := range strings.Fields(strings.ToLower(txt)) {
		if slices.Contains(ok, strings.TrimPrefix(f, "+")) {
			return true
		}
	}
	return false
}

func dkimKeyOf(txt string) string {
	for _, f := range strings.Split(txt, ";") {
		if k, v, ok := strings.Cut(strings.TrimSpace(f), "="); ok && strings.TrimSpace(k) == "p" {
			return strings.Join(strings.Fields(v), "")
		}
	}
	return ""
}

func dnsNotFound(err error) bool {
	var de *net.DNSError
	return errors.As(err, &de) && de.IsNotFound
}

// checkMailRecord compares one record with the public DNS.
func (s *Server) checkMailRecord(ctx context.Context, d sqlc.MailDomain, r mailRecordBody) string {
	if r.Type == "MX" {
		mx, err := s.mailResolver().LookupMX(ctx, d.Name)
		switch {
		case err != nil && !dnsNotFound(err):
			return "error"
		case s.hasOurMX(mx):
			return "ok"
		case len(mx) > 0:
			return "different"
		}
		return "missing"
	}
	txts, err := s.mailResolver().LookupTXT(ctx, r.Name)
	if err != nil && !dnsNotFound(err) {
		return "error"
	}
	status := "missing"
	for _, t := range txts {
		if !mailTXTKind(r.Purpose, t) {
			continue
		}
		switch r.Purpose {
		case "spf":
			if s.spfAllows(t) {
				return "ok"
			}
		case "dkim":
			if dkimKeyOf(t) == d.DkimPublic {
				return "ok"
			}
		default:
			return "ok"
		}
		status = "different"
	}
	return status
}

func (s *Server) hasOurMX(mx []*net.MX) bool {
	return slices.ContainsFunc(mx, func(m *net.MX) bool {
		return strings.EqualFold(strings.TrimSuffix(m.Host, "."), s.Cfg.MailHostname)
	})
}

// mailOwned reports whether the public DNS shows that the domain is the
// customer's: it already sends its mail here, or has the customer's token.
// Only who controls the domain can set either.
func (s *Server) mailOwned(ctx context.Context, d sqlc.MailDomain) bool {
	if txts, err := s.mailResolver().LookupTXT(ctx, d.Name); err == nil && slices.Contains(txts, mailVerifyPrefix+d.VerifyToken) {
		return true
	}
	mx, err := s.mailResolver().LookupMX(ctx, d.Name)
	return err == nil && s.hasOurMX(mx)
}

// mailZone finds the account's zone on this server that holds the domain.
func (s *Server) mailZone(ctx context.Context, account uuid.UUID, domain string) (*sqlc.DnsZone, error) {
	if s.DNS == nil {
		return nil, nil
	}
	zones, err := s.Q.ListDNSZones(ctx, account)
	if err != nil {
		return nil, err
	}
	var best *sqlc.DnsZone
	for _, z := range zones {
		if (z.Name == domain || strings.HasSuffix(domain, "."+z.Name)) && (best == nil || len(z.Name) > len(best.Name)) {
			best = &sqlc.DnsZone{ID: z.ID, AccountID: z.AccountID, Name: z.Name, Dnssec: z.Dnssec}
		}
	}
	return best, nil
}

// zoneMailRecords are the domain's records as rows of the zone.
func (s *Server) zoneMailRecords(zone string, d sqlc.MailDomain) (map[string]validate.DNSRecord, error) {
	out := map[string]validate.DNSRecord{}
	for _, r := range s.mailRecords(d) {
		content := r.Content
		if r.Type == "MX" {
			content += "."
		}
		rec, err := validate.CheckDNSRecord(zone, r.Name+".", r.Type, content, 0, r.Priority)
		if err != nil {
			return nil, err
		}
		out[r.Purpose] = rec
	}
	return out, nil
}

// addMailRecords adds the records the domain's zone lacks. A record of the
// same kind that is already there is the customer's choice and stays.
func (s *Server) addMailRecords(ctx context.Context, a sqlc.HostingAccount, d sqlc.MailDomain) (int, error) {
	z, err := s.mailZone(ctx, a.ID, d.Name)
	if err != nil || z == nil {
		return 0, err
	}
	want, err := s.zoneMailRecords(z.Name, d)
	if err != nil {
		return 0, err
	}
	added := []string{}
	err = s.dnsTx(ctx, func(q *sqlc.Queries) (sqlc.DnsZone, error) {
		// Read again under the lock, so a DNSSEC switch just made is kept.
		locked, err := q.LockDNSZone(ctx, z.ID)
		if err != nil {
			return locked, err
		}
		rows, err := q.ListDNSRecords(ctx, z.ID)
		if err != nil {
			return locked, err
		}
		for _, purpose := range []string{"mx", "spf", "dkim", "dmarc"} {
			r := want[purpose]
			if slices.ContainsFunc(rows, func(o sqlc.DnsRecord) bool {
				return o.Name == r.Name && (o.Type == "CNAME" || o.Type == r.Type && (r.Type == "MX" || mailTXTKind(purpose, o.Content)))
			}) {
				continue
			}
			if len(rows)+len(added) >= MaxDNSRecordsPerZone {
				return locked, apiErr(http.StatusConflict, "dns_record_limit")
			}
			if _, err := q.CreateDNSRecord(ctx, sqlc.CreateDNSRecordParams{ZoneID: z.ID, Name: r.Name, Type: r.Type, Content: r.Content, Ttl: int32(r.TTL), Priority: priority32(r.Priority)}); err != nil { // #nosec G115 -- 60..86400
				return locked, err
			}
			added = append(added, purpose)
		}
		return locked, nil
	})
	if len(added) > 0 || err != nil {
		s.auditDNS(ctx, "mail.dns.add", "dns_zone", z.ID.String(), map[string]any{"account": a.Name, "zone": z.Name, "domain": d.Name, "records": added}, err)
	}
	return len(added), err
}

// removeMailRecords removes exactly the records addMailRecords makes.
func (s *Server) removeMailRecords(ctx context.Context, a sqlc.HostingAccount, d sqlc.MailDomain) error {
	z, err := s.mailZone(ctx, a.ID, d.Name)
	if err != nil || z == nil {
		return err
	}
	want, err := s.zoneMailRecords(z.Name, d)
	if err != nil {
		return err
	}
	removed := []string{}
	err = s.dnsTx(ctx, func(q *sqlc.Queries) (sqlc.DnsZone, error) {
		locked, err := q.LockDNSZone(ctx, z.ID)
		if err != nil {
			return locked, err
		}
		rows, err := q.ListDNSRecords(ctx, z.ID)
		if err != nil {
			return locked, err
		}
		for purpose, r := range want {
			for _, o := range rows {
				if o.Name == r.Name && o.Type == r.Type && o.Content == r.Content {
					if err := q.DeleteDNSRecord(ctx, sqlc.DeleteDNSRecordParams{ID: o.ID, ZoneID: z.ID}); err != nil {
						return locked, err
					}
					removed = append(removed, purpose)
				}
			}
		}
		return locked, nil
	})
	if len(removed) > 0 || err != nil {
		slices.Sort(removed)
		s.auditDNS(ctx, "mail.dns.remove", "dns_zone", z.ID.String(), map[string]any{"account": a.Name, "zone": z.Name, "domain": d.Name, "records": removed}, err)
	}
	return err
}

func (s *Server) registerMailDNS(tags []string) {
	type idIn struct {
		ID uuid.UUID `path:"id"`
	}
	type dnsOut struct {
		Body struct {
			Records []mailRecordBody `json:"records"`
			ZoneID  *uuid.UUID       `json:"zone_id,omitempty" doc:"The domain's zone on this server, if it has one"`
		}
	}
	huma.Register(s.api, op("checkMailDNS", http.MethodGet, "/api/v1/mail/domains/{id}/dns", "The DNS records a mail domain needs, checked against the public DNS", tags, false),
		func(ctx context.Context, in *idIn) (*dnsOut, error) {
			d, a, _, err := s.loadMailDomainFor(ctx, in.ID, false)
			if err != nil {
				return nil, err
			}
			if s.Cfg == nil || s.Cfg.MailHostname == "" {
				return nil, apiErr(http.StatusServiceUnavailable, "mail_unavailable")
			}
			out := &dnsOut{}
			out.Body.Records = s.mailRecords(d)
			z, err := s.mailZone(ctx, a.ID, d.Name)
			if err != nil {
				return nil, errInternal()
			}
			if z != nil {
				out.Body.ZoneID = &z.ID
			}
			lctx, cancel := context.WithTimeout(ctx, mailDNSTimeout)
			defer cancel()
			var wg sync.WaitGroup
			for i := range out.Body.Records {
				wg.Go(func() { out.Body.Records[i].Status = s.checkMailRecord(lctx, d, out.Body.Records[i]) })
			}
			wg.Wait()
			return out, nil
		})

	type addOut struct {
		Body struct {
			Added int `json:"added"`
		}
	}
	huma.Register(s.api, op("addMailDNS", http.MethodPost, "/api/v1/mail/domains/{id}/dns", "Add the missing mail records to the domain's zone on this server", tags, false),
		func(ctx context.Context, in *idIn) (*addOut, error) {
			d, a, _, err := s.loadMailDomainFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			if z, err := s.mailZone(ctx, a.ID, d.Name); err != nil {
				return nil, errInternal()
			} else if z == nil {
				return nil, apiErr(http.StatusConflict, "mail_no_zone")
			}
			n, err := s.addMailRecords(ctx, a, d)
			if err != nil {
				return nil, err
			}
			o := &addOut{}
			o.Body.Added = n
			return o, nil
		})

	type verifyOut struct{ Body mailDomainBody }
	huma.Register(s.api, op("verifyMailDomain", http.MethodPost, "/api/v1/mail/domains/{id}/verify", "Check in the public DNS that the domain is the customer's, and start accepting its mail", tags, false),
		func(ctx context.Context, in *idIn) (*verifyOut, error) {
			d, a, _, err := s.loadMailDomainFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			if d.VerifiedAt != nil {
				return &verifyOut{Body: toMailDomain(d, 0, 0)}, nil
			}
			lctx, cancel := context.WithTimeout(ctx, mailDNSTimeout)
			owned := s.mailOwned(lctx, d)
			cancel()
			if !owned {
				return nil, apiErr(http.StatusConflict, "mail_not_verified")
			}
			err = s.mailTx(ctx, a.ID, func(q *sqlc.Queries) error {
				if held, err := q.MailNameHeldByOther(ctx, sqlc.MailNameHeldByOtherParams{AccountID: a.ID, Name: d.Name}); err != nil {
					return err
				} else if held {
					return apiErr(http.StatusConflict, "mail_domain_taken")
				}
				v, err := q.SetMailDomainVerified(ctx, d.ID)
				if errors.Is(err, pgx.ErrNoRows) {
					return nil // verified meanwhile
				}
				if err == nil {
					d = v
				}
				return err
			}, nil)
			s.auditDB(ctx, a, "mail.domain.verify", "mail_domain", d.ID, err, map[string]any{"domain": d.Name})
			if err != nil {
				return nil, err
			}
			return &verifyOut{Body: toMailDomain(d, 0, 0)}, nil
		})
}

// mailUse is one mailbox's use of its quota.
type mailUse struct{ bytes, messages int64 }

// mailUseCache keeps the last answer for a minute: asking means reading
// every mailbox's index on the server.
type mailUseCache struct {
	mu sync.Mutex
	at time.Time
	m  map[string]mailUse
}

func (c *mailUseCache) get(ctx context.Context, s *Server) (map[string]mailUse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m != nil && s.now().Sub(c.at) < time.Minute {
		return c.m, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r, err := s.Agent.MailUsage(ctx)
	if err != nil {
		s.Log.Warn("mail.usage", "err", err)
		return nil, err
	}
	c.m, c.at = make(map[string]mailUse, len(r)), s.now()
	for a, u := range r {
		c.m[a] = mailUse{bytes: int64(min(u.GetBytes(), 1<<62)), messages: int64(min(u.GetMessages(), 1<<62))} // #nosec G115 -- capped
	}
	return c.m, nil
}
