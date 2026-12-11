package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/dnscheck"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

// Limits on what one account may hold. The agent refuses more than 200 sites
// and 100 names per site; an account's limits.sites can lower the first.
const (
	maxSitesPerAccount = 200
	maxDomainsPerSite  = 100
)

type siteBody struct {
	ID          uuid.UUID `json:"id"`
	AccountID   uuid.UUID `json:"account_id"`
	AccountName string    `json:"account_name"`
	// PrimaryDomain is the stored (punycode) name; PrimaryDomainDisplay is
	// the same name in Unicode, for showing.
	PrimaryDomain        string    `json:"primary_domain" example:"example.com"`
	PrimaryDomainDisplay string    `json:"primary_domain_display" example:"example.com"`
	DomainCount          int32     `json:"domain_count"`
	DocRoot              string    `json:"doc_root" example:"sites/example.com/public" doc:"Document root, relative to the account home"`
	PHPVersion           string    `json:"php_version" example:"8.4" doc:"PHP version; empty for a static site"`
	Status               string    `json:"status" enum:"provisioning,active,deleting,error"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

type domainBody struct {
	ID                uuid.UUID        `json:"id"`
	Name              string           `json:"name" example:"xn--mnchen-3ya.de" doc:"Stored name (punycode for internationalised names)"`
	DisplayName       string           `json:"display_name" example:"münchen.de"`
	IsPrimary         bool             `json:"is_primary"`
	RedirectToPrimary bool             `json:"redirect_to_primary" doc:"Visitors are sent to the site's primary domain"`
	DNS               *dnscheck.Result `json:"dns,omitempty" doc:"Last DNS check; absent until the first one"`
	DNSCheckedAt      *time.Time       `json:"dns_checked_at,omitempty"`
	Certificate       *certBody        `json:"certificate,omitempty" doc:"HTTPS certificate; absent until one is requested (after the DNS check passes) or uploaded"`
	CreatedAt         time.Time        `json:"created_at"`
}

type certBody struct {
	Source      string     `json:"source" enum:"acme,uploaded" doc:"acme: obtained and renewed automatically; uploaded: your own"`
	Status      string     `json:"status" enum:"pending,issued,failed,expiring,expired"`
	RequestedAt time.Time  `json:"requested_at"`
	CheckedAt   *time.Time `json:"checked_at,omitempty"`
	NotAfter    *time.Time `json:"not_after,omitempty"`
	Issuer      string     `json:"issuer,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
}

func toCertBody(c sqlc.Certificate) *certBody {
	b := &certBody{Source: c.Source, Status: c.Status, RequestedAt: c.RequestedAt, CheckedAt: c.CheckedAt, NotAfter: c.NotAfter}
	if c.Issuer != nil {
		b.Issuer = *c.Issuer
	}
	if c.LastError != nil {
		b.LastError = *c.LastError
	}
	return b
}

type siteAccount struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	Status    string    `json:"status" enum:"provisioning,active,suspended,deleting,error"`
	LastError string    `json:"last_error,omitempty" doc:"Stable error code from the account's last failed change"`
}

type siteDetail struct {
	Site    siteBody     `json:"site"`
	Account siteAccount  `json:"account"`
	Domains []domainBody `json:"domains"`
}

// siteChange is returned by every endpoint that starts a background change.
type siteChange struct {
	Body struct {
		Site siteBody `json:"site"`
		Job  jobBody  `json:"job"`
	}
}

func toSiteBody(s sqlc.Site, accountName, primary string, domainCount int32) siteBody {
	b := siteBody{
		ID: s.ID, AccountID: s.AccountID, AccountName: accountName,
		PrimaryDomain: primary, PrimaryDomainDisplay: validate.DisplayDomain(primary), DomainCount: domainCount,
		DocRoot: s.DocRoot, Status: s.Status, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
	}
	if s.PhpVersion != nil {
		b.PHPVersion = *s.PhpVersion
	}
	return b
}

func toDomainBody(d sqlc.Domain, cert *sqlc.Certificate) domainBody {
	b := domainBody{
		ID: d.ID, Name: d.Name, DisplayName: validate.DisplayDomain(d.Name), IsPrimary: d.IsPrimary,
		RedirectToPrimary: d.RedirectToPrimary, DNSCheckedAt: d.DnsCheckedAt, CreatedAt: d.CreatedAt,
	}
	if cert != nil {
		b.Certificate = toCertBody(*cert)
	}
	if len(d.DnsCheck) > 0 {
		var r dnscheck.Result
		if json.Unmarshal(d.DnsCheck, &r) == nil {
			b.DNS = &r
		}
	}
	return b
}

// accountResource is the authz resource for anything inside an account.
func (s *Server) accountResource(ctx context.Context, a sqlc.HostingAccount) (authz.Resource, error) {
	u, err := s.Q.GetUserByID(ctx, a.OwnerID)
	if err != nil {
		return authz.Resource{}, errInternal()
	}
	return authz.Resource{OwnerID: &a.OwnerID, OwnerParentID: u.ParentID}, nil
}

// loadSiteFor fetches a site with its account and checks the caller may
// perform action on it. Callers who may not read it get 404.
func (s *Server) loadSiteFor(ctx context.Context, id uuid.UUID, action authz.Action) (sqlc.Site, sqlc.HostingAccount, error) {
	if _, err := s.active(ctx); err != nil {
		return sqlc.Site{}, sqlc.HostingAccount{}, err
	}
	site, err := s.Q.GetSite(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return site, sqlc.HostingAccount{}, errNotFound()
	} else if err != nil {
		return site, sqlc.HostingAccount{}, errInternal()
	}
	a, err := s.Q.GetHostingAccount(ctx, site.AccountID)
	if err != nil {
		return site, a, errInternal()
	}
	res, err := s.accountResource(ctx, a)
	if err != nil {
		return site, a, err
	}
	if _, err := s.authorize(ctx, authz.SiteRead, res, "site", id.String()); err != nil {
		return site, a, err
	}
	if action != authz.SiteRead {
		if _, err := s.authorize(ctx, action, res, "site", id.String()); err != nil {
			return site, a, errForbidden()
		}
	}
	return site, a, nil
}

// loadDomainFor fetches a domain and its site, checking DomainWrite.
func (s *Server) loadDomainFor(ctx context.Context, id uuid.UUID) (sqlc.Domain, sqlc.Site, sqlc.HostingAccount, error) {
	if _, err := s.active(ctx); err != nil {
		return sqlc.Domain{}, sqlc.Site{}, sqlc.HostingAccount{}, err
	}
	d, err := s.Q.GetDomain(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, sqlc.Site{}, sqlc.HostingAccount{}, errNotFound()
	} else if err != nil {
		return d, sqlc.Site{}, sqlc.HostingAccount{}, errInternal()
	}
	if d.SiteID == nil {
		return d, sqlc.Site{}, sqlc.HostingAccount{}, errNotFound() // an app's domain
	}
	site, a, err := s.loadSiteFor(ctx, *d.SiteID, authz.DomainWrite)
	return d, site, a, err
}

// siteSummary reloads a site's list row (primary domain and domain count).
func (s *Server) siteSummary(ctx context.Context, site sqlc.Site, accountName string) (siteBody, error) {
	rows, err := s.Q.ListSites(ctx, sqlc.ListSitesParams{AccountID: &site.AccountID})
	if err != nil {
		return siteBody{}, errInternal()
	}
	for _, r := range rows {
		if r.Site.ID == site.ID {
			return toSiteBody(r.Site, r.AccountName, r.PrimaryDomain, r.DomainCount), nil
		}
	}
	// Deleted by a job in the meantime: report what we had.
	return toSiteBody(site, accountName, "", 0), nil
}

// changeSites runs mutate and marks the account busy in one transaction,
// then queues the account's apply job. Only one change per account runs at
// a time: a second request gets 409 account_busy. mutate returns the site
// the change is about.
func (s *Server) changeSites(ctx context.Context, a sqlc.HostingAccount, auditAction string, meta map[string]any,
	mutate func(q *sqlc.Queries) (sqlc.Site, error),
) (*siteChange, error) {
	p, err := s.active(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.limit(ctx, ratelimit.ExpensivePerUsr, p.UserID.String()); err != nil {
		return nil, err
	}
	var site sqlc.Site
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := s.Q.WithTx(tx)
		if _, err := q.StartSiteChange(ctx, a.ID); err != nil {
			return err
		}
		site, err = mutate(q)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apiErr(http.StatusConflict, "account_busy")
	}
	var he huma.StatusError
	if errors.As(err, &he) {
		return nil, err
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return nil, apiErr(http.StatusConflict, "domain_taken")
	}
	if err != nil {
		s.Log.Error("sites.change", "err", err)
		return nil, errInternal()
	}
	job, err := s.Jobs.EnqueueSiteApply(ctx, p.UserID, a.ID, site.ID)
	if err != nil {
		// Leave the account retryable instead of stuck in "provisioning".
		code := "queue_failed"
		_, _ = s.Q.SetHostingAccountState(context.WithoutCancel(ctx), sqlc.SetHostingAccountStateParams{
			ID: a.ID, Status: jobs.AccountError, DesiredStatus: a.DesiredStatus, LastError: &code,
		})
		return nil, errInternal()
	}
	if meta == nil {
		meta = map[string]any{}
	}
	meta["account"], meta["job_id"] = a.Name, job.ID.String()
	_ = s.Audit.Write(ctx, audit.Entry{Action: auditAction, TargetType: "site", TargetID: site.ID.String(), Metadata: meta})
	body, err := s.siteSummary(ctx, site, a.Name)
	if err != nil {
		return nil, err
	}
	out := &siteChange{}
	out.Body.Site, out.Body.Job = body, toJobBody(job)
	return out, nil
}

// phpVersions asks the agent which PHP versions the site image offers.
func (s *Server) phpVersions(ctx context.Context) ([]string, error) {
	si, err := s.Agent.SystemInfo(ctx)
	if err != nil {
		s.Log.Warn("agent.system_info", "err", err)
		return nil, apiErr(http.StatusBadGateway, "agent_unavailable")
	}
	return si.GetPhpVersions(), nil
}

// checkPHP validates a requested PHP version ("" = static).
func (s *Server) checkPHP(ctx context.Context, v string) (*string, error) {
	if v == "" {
		return nil, nil //nolint:nilnil // nil means "static site", not an error
	}
	versions, err := s.phpVersions(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(versions, v) {
		return nil, apiErr(http.StatusUnprocessableEntity, "php_version_unavailable")
	}
	return &v, nil
}

// domainNames validates a domain the user typed and returns the names to
// add: the domain, plus www.<domain> when asked for and not already www.
func (s *Server) domainNames(raw string, addWWW bool) ([]string, error) {
	d, err := validate.SiteDomain(raw)
	if err != nil {
		return nil, apiErr(http.StatusUnprocessableEntity, "invalid_domain")
	}
	if s.Cfg != nil && (strings.EqualFold(d, s.Cfg.PublicURL.Hostname()) || d == s.Cfg.MailHostname) {
		return nil, apiErr(http.StatusUnprocessableEntity, "domain_reserved")
	}
	names := []string{d}
	if addWWW && !strings.HasPrefix(d, "www.") {
		w, err := validate.Domain("www." + d)
		if err != nil {
			return nil, apiErr(http.StatusUnprocessableEntity, "invalid_domain")
		}
		names = append(names, w)
	}
	return names, nil
}

func requireNotDeleting(site sqlc.Site) error {
	if site.Status == jobs.SiteDeleting {
		return apiErr(http.StatusConflict, "site_deleting")
	}
	return nil
}

func (s *Server) registerSites() {
	tags := []string{"sites"}
	accepted := func(id, method, path, summary string) huma.Operation {
		o := op(id, method, path, summary, tags, false)
		o.DefaultStatus = http.StatusAccepted
		return o
	}

	type optionsOut struct {
		Body struct {
			PHPVersions []string `json:"php_versions" doc:"PHP versions sites can use on this server"`
			ServerIPs   []string `json:"server_ips" doc:"This server's public addresses, for DNS records; empty when not configured"`
		}
	}
	huma.Register(s.api, op("getSiteOptions", http.MethodGet, "/api/v1/sites/options", "Choices for creating and changing sites", tags, false),
		func(ctx context.Context, _ *struct{}) (*optionsOut, error) {
			if _, err := s.active(ctx); err != nil {
				return nil, err
			}
			versions, err := s.phpVersions(ctx)
			if err != nil {
				return nil, err
			}
			o := &optionsOut{}
			o.Body.PHPVersions = append([]string{}, versions...)
			o.Body.ServerIPs = []string{}
			if s.Cfg != nil {
				for _, a := range s.Cfg.ServerIPs {
					o.Body.ServerIPs = append(o.Body.ServerIPs, a.String())
				}
			}
			return o, nil
		})

	type listIn struct {
		AccountID uuid.UUID `query:"account_id" doc:"Only sites in this hosting account"`
	}
	type listOut struct {
		Body struct {
			Items []siteBody `json:"items"`
		}
	}
	huma.Register(s.api, op("listSites", http.MethodGet, "/api/v1/sites", "List sites the caller can see", tags, false),
		func(ctx context.Context, in *listIn) (*listOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			params := sqlc.ListSitesParams{}
			if p.Role != authz.RoleAdmin {
				params.UserID = &p.UserID
			}
			if in.AccountID != uuid.Nil {
				params.AccountID = &in.AccountID
			}
			rows, err := s.Q.ListSites(ctx, params)
			if err != nil {
				return nil, errInternal()
			}
			o := &listOut{}
			o.Body.Items = make([]siteBody, 0, len(rows))
			for _, r := range rows {
				o.Body.Items = append(o.Body.Items, toSiteBody(r.Site, r.AccountName, r.PrimaryDomain, r.DomainCount))
			}
			return o, nil
		})

	type createIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			Domain     string  `json:"domain" minLength:"1" maxLength:"253" example:"example.com" doc:"Primary domain; internationalised names are accepted"`
			AddWWW     bool    `json:"add_www,omitempty" doc:"Also serve www.<domain>"`
			PHPVersion *string `json:"php_version,omitempty" maxLength:"8" example:"8.4" doc:"PHP version; empty string for a static site; omitted uses the account's default"`
			DocRoot    string  `json:"doc_root,omitempty" maxLength:"255" doc:"Document root relative to the account home; default sites/<domain>/public"`
		}
	}
	huma.Register(s.api, accepted("createSite", http.MethodPost, "/api/v1/accounts/{id}/sites", "Create a site in a hosting account"),
		func(ctx context.Context, in *createIn) (*siteChange, error) {
			if _, err := s.active(ctx); err != nil {
				return nil, err
			}
			a, err := s.Q.GetHostingAccount(ctx, in.AccountID)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, errNotFound()
			} else if err != nil {
				return nil, errInternal()
			}
			res, err := s.accountResource(ctx, a)
			if err != nil {
				return nil, err
			}
			if _, err := s.authorize(ctx, authz.SiteCreate, res, "hosting_account", a.ID.String()); err != nil {
				return nil, err
			}
			names, err := s.domainNames(in.Body.Domain, in.Body.AddWWW)
			if err != nil {
				return nil, err
			}
			docRoot := validate.DefaultDocRoot(names[0])
			if in.Body.DocRoot != "" {
				if docRoot, err = validate.DocRoot(in.Body.DocRoot); err != nil {
					return nil, apiErr(http.StatusUnprocessableEntity, "invalid_doc_root")
				}
			}
			want := a.PhpDefault
			if in.Body.PHPVersion != nil {
				want = *in.Body.PHPVersion
			}
			php, err := s.checkPHP(ctx, want)
			if err != nil {
				return nil, err
			}
			siteLimit := maxSitesPerAccount
			var lim struct {
				Sites int `json:"sites"`
			}
			if json.Unmarshal(a.Limits, &lim) == nil && lim.Sites > 0 {
				siteLimit = min(lim.Sites, maxSitesPerAccount)
			}
			return s.changeSites(ctx, a, "site.create", map[string]any{"domain": names[0]}, func(q *sqlc.Queries) (sqlc.Site, error) {
				n, err := q.CountSitesForAccount(ctx, a.ID)
				if err != nil {
					return sqlc.Site{}, err
				}
				if int(n) >= siteLimit {
					return sqlc.Site{}, apiErr(http.StatusConflict, "site_limit_reached")
				}
				site, err := q.CreateSite(ctx, sqlc.CreateSiteParams{AccountID: a.ID, DocRoot: docRoot, PhpVersion: php})
				if err != nil {
					return site, err
				}
				// www.<domain> sends visitors to the domain itself.
				for i, name := range names {
					if _, err := q.CreateDomain(ctx, sqlc.CreateDomainParams{
						SiteID: site.ID, Name: name, IsPrimary: i == 0, RedirectToPrimary: i > 0,
					}); err != nil {
						return site, err
					}
				}
				return site, nil
			})
		})

	type idIn struct {
		ID uuid.UUID `path:"id"`
	}
	type detailOut struct{ Body siteDetail }
	huma.Register(s.api, op("getSite", http.MethodGet, "/api/v1/sites/{id}", "Get a site with its domains", tags, false),
		func(ctx context.Context, in *idIn) (*detailOut, error) {
			site, a, err := s.loadSiteFor(ctx, in.ID, authz.SiteRead)
			if err != nil {
				return nil, err
			}
			ds, err := s.Q.ListDomainsForSite(ctx, site.ID)
			if err != nil {
				return nil, errInternal()
			}
			cs, err := s.Q.ListCertificatesForSite(ctx, site.ID)
			if err != nil {
				return nil, errInternal()
			}
			certOf := make(map[uuid.UUID]*sqlc.Certificate, len(cs))
			for i := range cs {
				certOf[cs[i].DomainID] = &cs[i]
			}
			o := &detailOut{}
			o.Body.Domains = make([]domainBody, 0, len(ds))
			primary := ""
			for _, d := range ds {
				o.Body.Domains = append(o.Body.Domains, toDomainBody(d, certOf[d.ID]))
				if d.IsPrimary {
					primary = d.Name
				}
			}
			o.Body.Site = toSiteBody(site, a.Name, primary, int32(len(ds))) //nolint:gosec // at most maxDomainsPerSite
			o.Body.Account = siteAccount{ID: a.ID, Name: a.Name, Status: a.Status}
			if a.LastError != nil {
				o.Body.Account.LastError = *a.LastError
			}
			return o, nil
		})

	type updateIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			PHPVersion *string `json:"php_version,omitempty" maxLength:"8" example:"8.4" doc:"New PHP version; empty string makes the site static"`
			DocRoot    *string `json:"doc_root,omitempty" maxLength:"255" doc:"New document root relative to the account home"`
		}
	}
	huma.Register(s.api, accepted("updateSite", http.MethodPatch, "/api/v1/sites/{id}", "Change a site's PHP version or document root"),
		func(ctx context.Context, in *updateIn) (*siteChange, error) {
			site, a, err := s.loadSiteFor(ctx, in.ID, authz.SiteUpdate)
			if err != nil {
				return nil, err
			}
			if err := requireNotDeleting(site); err != nil {
				return nil, err
			}
			php, docRoot := site.PhpVersion, site.DocRoot
			if in.Body.PHPVersion != nil {
				if php, err = s.checkPHP(ctx, *in.Body.PHPVersion); err != nil {
					return nil, err
				}
			}
			if in.Body.DocRoot != nil {
				if docRoot, err = validate.DocRoot(*in.Body.DocRoot); err != nil {
					return nil, apiErr(http.StatusUnprocessableEntity, "invalid_doc_root")
				}
			}
			meta := map[string]any{"doc_root": docRoot, "php_version": ""}
			if php != nil {
				meta["php_version"] = *php
			}
			return s.changeSites(ctx, a, "site.update", meta, func(q *sqlc.Queries) (sqlc.Site, error) {
				return q.UpdateSite(ctx, sqlc.UpdateSiteParams{ID: site.ID, PhpVersion: php, DocRoot: docRoot})
			})
		})

	huma.Register(s.api, accepted("applySite", http.MethodPost, "/api/v1/sites/{id}/apply", "Write the site's web server config again (retry after a failure)"),
		func(ctx context.Context, in *idIn) (*siteChange, error) {
			site, a, err := s.loadSiteFor(ctx, in.ID, authz.SiteUpdate)
			if err != nil {
				return nil, err
			}
			return s.changeSites(ctx, a, "site.apply", nil, func(q *sqlc.Queries) (sqlc.Site, error) {
				if site.Status != jobs.SiteDeleting {
					if err := q.MarkSiteProvisioning(ctx, site.ID); err != nil {
						return site, err
					}
				}
				return site, nil
			})
		})

	type deleteIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Confirm string `json:"confirm" maxLength:"1024" example:"example.com" doc:"Must equal the site's primary domain"`
		}
	}
	huma.Register(s.api, accepted("deleteSite", http.MethodDelete, "/api/v1/sites/{id}", "Delete a site (its files stay in the account home)"),
		func(ctx context.Context, in *deleteIn) (*siteChange, error) {
			site, a, err := s.loadSiteFor(ctx, in.ID, authz.SiteDelete)
			if err != nil {
				return nil, err
			}
			ds, err := s.Q.ListDomainsForSite(ctx, site.ID)
			if err != nil {
				return nil, errInternal()
			}
			ok := false
			for _, d := range ds {
				if d.IsPrimary && (in.Body.Confirm == d.Name || in.Body.Confirm == validate.DisplayDomain(d.Name)) {
					ok = true
				}
			}
			if !ok {
				return nil, apiErr(http.StatusUnprocessableEntity, "confirm_mismatch")
			}
			return s.changeSites(ctx, a, "site.delete", nil, func(q *sqlc.Queries) (sqlc.Site, error) {
				return q.MarkSiteDeleting(ctx, site.ID)
			})
		})

	type addDomainIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Name   string `json:"name" minLength:"1" maxLength:"253" example:"shop.example.com"`
			AddWWW bool   `json:"add_www,omitempty" doc:"Also add www.<name>"`
		}
	}
	huma.Register(s.api, accepted("addDomain", http.MethodPost, "/api/v1/sites/{id}/domains", "Add a domain to a site"),
		func(ctx context.Context, in *addDomainIn) (*siteChange, error) {
			site, a, err := s.loadSiteFor(ctx, in.ID, authz.DomainWrite)
			if err != nil {
				return nil, err
			}
			if err := requireNotDeleting(site); err != nil {
				return nil, err
			}
			names, err := s.domainNames(in.Body.Name, in.Body.AddWWW)
			if err != nil {
				return nil, err
			}
			return s.changeSites(ctx, a, "domain.add", map[string]any{"names": names}, func(q *sqlc.Queries) (sqlc.Site, error) {
				n, err := q.CountDomainsForSite(ctx, site.ID)
				if err != nil {
					return site, err
				}
				if int(n)+len(names) > maxDomainsPerSite {
					return site, apiErr(http.StatusConflict, "domain_limit_reached")
				}
				for _, name := range names {
					if _, err := q.CreateDomain(ctx, sqlc.CreateDomainParams{SiteID: site.ID, Name: name}); err != nil {
						return site, err
					}
				}
				return site, q.MarkSiteProvisioning(ctx, site.ID)
			})
		})

	type domainIDIn struct {
		ID uuid.UUID `path:"id"`
	}
	huma.Register(s.api, accepted("deleteDomain", http.MethodDelete, "/api/v1/domains/{id}", "Remove a domain from its site"),
		func(ctx context.Context, in *domainIDIn) (*siteChange, error) {
			d, site, a, err := s.loadDomainFor(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if err := requireNotDeleting(site); err != nil {
				return nil, err
			}
			if d.IsPrimary {
				return nil, apiErr(http.StatusConflict, "domain_is_primary")
			}
			return s.changeSites(ctx, a, "domain.delete", map[string]any{"name": d.Name}, func(q *sqlc.Queries) (sqlc.Site, error) {
				if err := q.DeleteDomain(ctx, d.ID); err != nil {
					return site, err
				}
				return site, q.MarkSiteProvisioning(ctx, site.ID)
			})
		})

	// Redirects point at the primary domain, so changing it rewrites the
	// edge config: a job, like every other domain change.
	huma.Register(s.api, accepted("makeDomainPrimary", http.MethodPost, "/api/v1/domains/{id}/primary", "Make a domain its site's primary domain"),
		func(ctx context.Context, in *domainIDIn) (*siteChange, error) {
			d, site, a, err := s.loadDomainFor(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if err := requireNotDeleting(site); err != nil {
				return nil, err
			}
			return s.changeSites(ctx, a, "domain.primary", map[string]any{"name": d.Name}, func(q *sqlc.Queries) (sqlc.Site, error) {
				if err := q.ClearPrimaryDomain(ctx, site.ID); err != nil {
					return site, err
				}
				if err := q.SetPrimaryDomain(ctx, d.ID); err != nil {
					return site, err
				}
				return site, q.MarkSiteProvisioning(ctx, site.ID)
			})
		})

	type domainPatchIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			RedirectToPrimary bool `json:"redirect_to_primary" doc:"Send this domain's visitors to the site's primary domain (301)"`
		}
	}
	huma.Register(s.api, accepted("updateDomain", http.MethodPatch, "/api/v1/domains/{id}", "Turn a domain's redirect to the primary domain on or off"),
		func(ctx context.Context, in *domainPatchIn) (*siteChange, error) {
			d, site, a, err := s.loadDomainFor(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if err := requireNotDeleting(site); err != nil {
				return nil, err
			}
			if d.IsPrimary && in.Body.RedirectToPrimary {
				return nil, apiErr(http.StatusConflict, "domain_is_primary")
			}
			return s.changeSites(ctx, a, "domain.redirect", map[string]any{"name": d.Name, "redirect": in.Body.RedirectToPrimary},
				func(q *sqlc.Queries) (sqlc.Site, error) {
					if err := q.SetDomainRedirect(ctx, sqlc.SetDomainRedirectParams{ID: d.ID, RedirectToPrimary: in.Body.RedirectToPrimary}); err != nil {
						return site, err
					}
					return site, q.MarkSiteProvisioning(ctx, site.ID)
				})
		})

	type domainOut struct{ Body domainBody }
	huma.Register(s.api, op("checkDomainDNS", http.MethodPost, "/api/v1/domains/{id}/dns-check", "Check that a domain's A/AAAA records point to this server", tags, false),
		func(ctx context.Context, in *domainIDIn) (*domainOut, error) {
			d, _, _, err := s.loadDomainFor(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			p, _ := s.active(ctx)
			if err := s.limit(ctx, ratelimit.ExpensivePerUsr, p.UserID.String()); err != nil {
				return nil, err
			}
			d, _, err = s.checkDNS(ctx, d)
			if err != nil {
				return nil, err
			}
			var cert *sqlc.Certificate
			if c, err := s.Q.GetCertificate(ctx, d.ID); err == nil {
				cert = &c
			}
			return &domainOut{Body: toDomainBody(d, cert)}, nil
		})

	s.registerCertificates(accepted)
}

// checkDNS looks a domain up now and stores the result.
func (s *Server) checkDNS(ctx context.Context, d sqlc.Domain) (sqlc.Domain, dnscheck.Result, error) {
	var server []netip.Addr
	var resolver dnscheck.Resolver = net.DefaultResolver
	if s.Cfg != nil {
		server, resolver = s.Cfg.ServerIPs, s.Cfg.Resolver()
	}
	res := dnscheck.Check(ctx, resolver, d.Name, server)
	b, err := json.Marshal(res)
	if err != nil {
		return d, res, errInternal()
	}
	if err := s.Q.SetDomainDNSCheck(ctx, sqlc.SetDomainDNSCheckParams{ID: d.ID, DnsCheck: b}); err != nil {
		return d, res, errInternal()
	}
	now := s.now()
	d.DnsCheck, d.DnsCheckedAt = b, &now
	return d, res, nil
}
