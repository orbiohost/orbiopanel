package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/net/publicsuffix"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/auth"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/limits"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

// Mail domains, mailboxes and aliases (PLAN §17). The rows are the source of
// truth; every change sends the whole state to the agent inside the same
// transaction, so a change the mail server refuses is not stored.

// Limits per account.
const (
	MaxMailDomains     = 100
	MaxMailAliases     = 500
	DefaultMailQuotaMB = 1024
	MaxMailQuotaMB     = 102_400
	mailDKIMSelector   = "orbio"
)

type mailDomainBody struct {
	ID          uuid.UUID `json:"id"`
	AccountID   uuid.UUID `json:"account_id"`
	Name        string    `json:"name" example:"example.com"`
	Verified    bool      `json:"verified" doc:"Whether the domain is known to be the customer's; the server accepts its mail only then"`
	VerifyToken string    `json:"verify_token" doc:"For a TXT record that shows the domain is yours"`
	Mailboxes   int       `json:"mailboxes"`
	Aliases     int       `json:"aliases"`
	CreatedAt   time.Time `json:"created_at"`
}

type mailboxBody struct {
	ID        uuid.UUID `json:"id"`
	Address   string    `json:"address" example:"ann@example.com"`
	Local     string    `json:"local" example:"ann"`
	QuotaMB   int       `json:"quota_mb"`
	Enabled   bool      `json:"enabled" doc:"False: mail still arrives, but the mailbox cannot sign in or send"`
	UsedBytes *int64    `json:"used_bytes,omitempty" doc:"Absent when the mail server could not be asked"`
	Messages  *int64    `json:"messages,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type mailAliasBody struct {
	ID           uuid.UUID `json:"id"`
	Local        string    `json:"local" example:"info" doc:"* for every address without a mailbox or alias of its own"`
	Destinations []string  `json:"destinations"`
	CreatedAt    time.Time `json:"created_at"`
}

type mailDomainDetail struct {
	Domain    mailDomainBody  `json:"domain"`
	Mailboxes []mailboxBody   `json:"mailboxes"`
	Aliases   []mailAliasBody `json:"aliases"`
	Hostname  string          `json:"hostname" doc:"The mail server's name, for mail programs"`
	Webmail   string          `json:"webmail_url" doc:"Where to read mail in the browser; empty if there is no webmail"`
}

func toMailDomain(d sqlc.MailDomain, boxes, aliases int) mailDomainBody {
	return mailDomainBody{ID: d.ID, AccountID: d.AccountID, Name: d.Name, Verified: d.VerifiedAt != nil, VerifyToken: mailVerifyPrefix + d.VerifyToken, Mailboxes: boxes, Aliases: aliases, CreatedAt: d.CreatedAt}
}

func toMailbox(m sqlc.Mailbox, domain string) mailboxBody {
	return mailboxBody{ID: m.ID, Address: m.Local + "@" + domain, Local: m.Local, QuotaMB: int(m.QuotaMb), Enabled: m.Enabled, CreatedAt: m.CreatedAt}
}

func toMailAlias(a sqlc.MailAlias) mailAliasBody {
	return mailAliasBody{ID: a.ID, Local: a.Local, Destinations: a.Destinations, CreatedAt: a.CreatedAt}
}

// mailOn reports whether this server handles mail.
func (s *Server) mailOn() bool {
	return s.Cfg != nil && s.Cfg.MailHostname != "" && s.Agent != nil && s.Keys != nil
}

// mailAccount loads the account for a mail call, as for DNS.
func (s *Server) mailAccount(ctx context.Context, id uuid.UUID, write bool) (sqlc.HostingAccount, *reqctx.Principal, error) {
	p, err := s.active(ctx)
	if err != nil {
		return sqlc.HostingAccount{}, nil, err
	}
	action := authz.MailRead
	if write {
		action = authz.MailWrite
	}
	a, _, err := s.loadAccountFor(ctx, id, action)
	if err != nil {
		return a, nil, err
	}
	if a.Status == jobs.AccountDeleting || a.DesiredStatus == jobs.DesireDeleted {
		return a, nil, apiErr(http.StatusConflict, "account_deleting")
	}
	if write {
		if !s.mailOn() {
			return a, nil, apiErr(http.StatusServiceUnavailable, "mail_unavailable")
		}
		if a.Status == jobs.AccountSuspended || a.DesiredStatus == jobs.DesireSuspended {
			return a, nil, apiErr(http.StatusConflict, "account_suspended")
		}
		if err := s.limit(ctx, ratelimit.MailPerUser, p.UserID.String()); err != nil {
			return a, nil, err
		}
	}
	return a, p, nil
}

func (s *Server) loadMailDomainFor(ctx context.Context, id uuid.UUID, write bool) (sqlc.MailDomain, sqlc.HostingAccount, *reqctx.Principal, error) {
	if _, err := s.active(ctx); err != nil {
		return sqlc.MailDomain{}, sqlc.HostingAccount{}, nil, err
	}
	d, err := s.Q.GetMailDomain(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, sqlc.HostingAccount{}, nil, errNotFound()
	} else if err != nil {
		return d, sqlc.HostingAccount{}, nil, errInternal()
	}
	a, p, err := s.mailAccount(ctx, d.AccountID, write)
	return d, a, p, err
}

// mailTx runs fn in a transaction, then makes the mail server match the rows;
// after, if set, runs last (removing mail the server no longer uses). If any
// step fails, nothing is stored and the regular sync restores the lists.
func (s *Server) mailTx(ctx context.Context, account uuid.UUID, fn func(q *sqlc.Queries) error, after func() error) error {
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := s.Q.WithTx(tx)
		if err := q.LockMail(ctx); err != nil {
			return err
		}
		if _, err := q.LockHostingAccount(ctx, account); err != nil {
			return err
		}
		if err := fn(q); err != nil {
			return err
		}
		if err := jobs.ApplyMail(ctx, q, s.Agent, s.Keys); err != nil {
			return s.mailAgentErr(err)
		}
		if after != nil {
			if err := after(); err != nil {
				return s.mailAgentErr(err)
			}
		}
		return nil
	})
	var he huma.StatusError
	switch {
	case err == nil || errors.As(err, &he):
		return err
	case errors.Is(err, pgx.ErrNoRows):
		return errNotFound()
	case isUniqueViolation(err):
		return apiErr(http.StatusConflict, "mail_duplicate")
	}
	s.Log.Error("mail.change", "err", err)
	return errInternal()
}

func (s *Server) mailAgentErr(err error) error {
	code := agentclient.ErrorCode(err)
	switch code {
	case "mail_unavailable":
		return apiErr(http.StatusServiceUnavailable, code)
	case "agent_unavailable":
	case "mail_failed":
		s.Log.Warn("agent.mail", "err", err)
	default:
		s.Log.Warn("agent.mail", "err", err)
		code = "agent_error"
	}
	return apiErr(http.StatusBadGateway, code)
}

// checkMailDomain refuses public suffixes and the server's own names.
func (s *Server) checkMailDomain(name string) (string, error) {
	n, err := validate.Domain(name)
	if err != nil {
		return "", apiErr(http.StatusUnprocessableEntity, "invalid_domain")
	}
	if _, err := publicsuffix.EffectiveTLDPlusOne(n); err != nil {
		return "", apiErr(http.StatusUnprocessableEntity, "dns_public_suffix")
	}
	if n == s.Cfg.MailHostname || n == s.Cfg.PublicURL.Hostname() {
		return "", apiErr(http.StatusConflict, "mail_domain_reserved")
	}
	return n, nil
}

// newDKIMKey makes a 2048-bit RSA key (what every receiver can check): the
// private key in PEM and the p= value of the DNS record.
func newDKIMKey() (string, string, error) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", "", err
	}
	priv, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return "", "", err
	}
	pub, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		return "", "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv})), base64.StdEncoding.EncodeToString(pub), nil
}

// mailPassword checks a mailbox password and hashes it for the mail server.
func (s *Server) mailPassword(ctx context.Context, password, address string) (string, error) {
	if err := auth.CheckPasswordPolicy(password, address); err != nil {
		return "", apiErr(http.StatusUnprocessableEntity, err.Error())
	}
	h, err := s.Hasher.HashForMail(ctx, password)
	if err != nil {
		return "", errInternal()
	}
	return h, nil
}

func (s *Server) mailDetail(ctx context.Context, d sqlc.MailDomain) (*mailDomainDetail, error) {
	boxes, err := s.Q.ListMailboxes(ctx, d.ID)
	if err != nil {
		return nil, errInternal()
	}
	aliases, err := s.Q.ListMailAliases(ctx, d.ID)
	if err != nil {
		return nil, errInternal()
	}
	out := &mailDomainDetail{Domain: toMailDomain(d, len(boxes), len(aliases)), Mailboxes: make([]mailboxBody, 0, len(boxes)), Aliases: make([]mailAliasBody, 0, len(aliases))}
	if s.Cfg != nil {
		out.Hostname, out.Webmail = s.Cfg.MailHostname, s.Cfg.WebmailURL
	}
	usage, usageErr := map[string]mailUse{}, errors.New("off")
	if len(boxes) > 0 && s.mailOn() {
		usage, usageErr = s.mailUse.get(ctx, s)
	}
	for _, m := range boxes {
		b := toMailbox(m, d.Name)
		if usageErr == nil {
			u := usage[b.Address] // none yet: the mailbox is empty
			b.UsedBytes, b.Messages = &u.bytes, &u.messages
		}
		out.Mailboxes = append(out.Mailboxes, b)
	}
	for _, a := range aliases {
		out.Aliases = append(out.Aliases, toMailAlias(a))
	}
	return out, nil
}

func (s *Server) registerMail() {
	tags := []string{"mail"}
	type accountIn struct {
		AccountID uuid.UUID `path:"id"`
	}
	type idIn struct {
		ID uuid.UUID `path:"id"`
	}
	type detailOut struct{ Body *mailDomainDetail }
	created := func(id, path, summary string) huma.Operation {
		o := op(id, http.MethodPost, path, summary, tags, false)
		o.DefaultStatus = http.StatusCreated
		return o
	}

	type listOut struct {
		Body struct {
			Enabled  bool             `json:"enabled" doc:"Whether this server handles mail"`
			Hostname string           `json:"hostname"`
			Items    []mailDomainBody `json:"items"`
			Limit    int              `json:"limit"`
		}
	}
	huma.Register(s.api, op("listMailDomains", http.MethodGet, "/api/v1/accounts/{id}/mail/domains", "List a hosting account's mail domains", tags, false),
		func(ctx context.Context, in *accountIn) (*listOut, error) {
			a, _, err := s.mailAccount(ctx, in.AccountID, false)
			if err != nil {
				return nil, err
			}
			rows, err := s.Q.ListMailDomains(ctx, a.ID)
			if err != nil {
				return nil, errInternal()
			}
			o := &listOut{}
			o.Body.Enabled, o.Body.Limit, o.Body.Items = s.mailOn(), MaxMailDomains, make([]mailDomainBody, 0, len(rows))
			if s.Cfg != nil {
				o.Body.Hostname = s.Cfg.MailHostname
			}
			for _, r := range rows {
				o.Body.Items = append(o.Body.Items, mailDomainBody{
					ID: r.ID, AccountID: r.AccountID, Name: r.Name, Verified: r.VerifiedAt != nil, VerifyToken: mailVerifyPrefix + r.VerifyToken,
					Mailboxes: int(r.Mailboxes), Aliases: int(r.Aliases), CreatedAt: r.CreatedAt,
				})
			}
			return o, nil
		})

	type createIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			Name string `json:"name" minLength:"3" maxLength:"253" example:"example.com"`
			DNS  *bool  `json:"dns,omitempty" doc:"Add the missing MX, SPF, DKIM and DMARC records if the domain's zone is on this server (default true)"`
		}
	}
	huma.Register(s.api, created("createMailDomain", "/api/v1/accounts/{id}/mail/domains", "Add a mail domain to a hosting account"), func(ctx context.Context, in *createIn) (*detailOut, error) {
		a, p, err := s.mailAccount(ctx, in.AccountID, true)
		if err != nil {
			return nil, err
		}
		name, err := s.checkMailDomain(in.Body.Name)
		if err != nil {
			return nil, err
		}
		id := uuid.Must(uuid.NewV7())
		priv, pub, err := newDKIMKey()
		if err != nil {
			return nil, errInternal()
		}
		sealed, err := s.Keys.Seal([]byte(priv), jobs.MailDKIMAAD(id))
		if err != nil {
			return nil, errInternal()
		}
		token := make([]byte, 16)
		if _, err := rand.Read(token); err != nil {
			return nil, errInternal()
		}
		row := sqlc.CreateMailDomainParams{ID: id, AccountID: a.ID, Name: name, VerifyToken: hex.EncodeToString(token), DkimSelector: mailDKIMSelector, DkimKeySealed: sealed, DkimPublic: pub}
		// An administrator answers for the domain; anyone else shows it in DNS.
		if p.Role == authz.RoleAdmin {
			now := s.now()
			row.VerifiedAt = &now
		}
		var d sqlc.MailDomain
		err = s.mailTx(ctx, a.ID, func(q *sqlc.Queries) error {
			if n, err := q.CountMailDomains(ctx, a.ID); err != nil {
				return err
			} else if n >= MaxMailDomains {
				return apiErr(http.StatusConflict, "mail_domain_limit")
			}
			if held, err := q.MailNameHeldByOther(ctx, sqlc.MailNameHeldByOtherParams{AccountID: a.ID, Name: name}); err != nil {
				return err
			} else if held {
				return apiErr(http.StatusConflict, "mail_domain_taken")
			}
			var err error
			d, err = q.CreateMailDomain(ctx, row)
			return err
		}, nil)
		s.auditDB(ctx, a, "mail.domain.create", "mail_domain", id, err, map[string]any{"domain": name, "verified": row.VerifiedAt != nil})
		if err != nil {
			return nil, err
		}
		if in.Body.DNS == nil || *in.Body.DNS {
			// The domain works without them; the DNS card shows what is missing.
			if _, err := s.addMailRecords(ctx, a, d); err != nil {
				s.Log.Warn("mail.dns", "domain", name, "err", err)
			}
		}
		out, err := s.mailDetail(ctx, d)
		return &detailOut{Body: out}, err
	})

	huma.Register(s.api, op("getMailDomain", http.MethodGet, "/api/v1/mail/domains/{id}", "A mail domain with its mailboxes and aliases", tags, false),
		func(ctx context.Context, in *idIn) (*detailOut, error) {
			d, _, _, err := s.loadMailDomainFor(ctx, in.ID, false)
			if err != nil {
				return nil, err
			}
			out, err := s.mailDetail(ctx, d)
			return &detailOut{Body: out}, err
		})

	huma.Register(s.api, op("deleteMailDomain", http.MethodDelete, "/api/v1/mail/domains/{id}", "Delete a mail domain with its mailboxes and all their mail (needs a recent sign-in)", tags, false),
		func(ctx context.Context, in *idIn) (*struct{}, error) {
			d, a, p, err := s.loadMailDomainFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			if err := s.requireReauth(p); err != nil {
				return nil, err
			}
			err = s.mailTx(ctx, a.ID, func(q *sqlc.Queries) error { return q.DeleteMailDomain(ctx, d.ID) },
				func() error { return s.Agent.MailRemoveData(ctx, mailAgentAccount(a), d.Name, "") })
			s.auditDB(ctx, a, "mail.domain.delete", "mail_domain", d.ID, err, map[string]any{"domain": d.Name})
			if err != nil {
				return nil, err
			}
			if err := s.removeMailRecords(ctx, a, d); err != nil {
				s.Log.Warn("mail.dns", "domain", d.Name, "err", err)
			}
			return nil, nil
		})

	s.registerMailboxes(tags)
	s.registerMailAliases(tags)
	s.registerMailDNS(tags)
}

func mailAgentAccount(a sqlc.HostingAccount) agentclient.Account {
	return agentclient.Account{Name: a.Name, UID: uint32(a.LinuxUid)} //nolint:gosec // CHECK constraint keeps it in 20000..59999
}

func (s *Server) registerMailboxes(tags []string) {
	type boxOut struct{ Body mailboxBody }
	type createIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Local    string `json:"local" minLength:"1" maxLength:"64" example:"ann" doc:"The part before the @"`
			Password string `json:"password" minLength:"1" maxLength:"512"`
			QuotaMB  int    `json:"quota_mb,omitempty" minimum:"0" maximum:"102400" doc:"Default 1024"`
		}
	}
	o := op("createMailbox", http.MethodPost, "/api/v1/mail/domains/{id}/mailboxes", "Add a mailbox", tags, false)
	o.DefaultStatus = http.StatusCreated
	huma.Register(s.api, o, func(ctx context.Context, in *createIn) (*boxOut, error) {
		d, a, _, err := s.loadMailDomainFor(ctx, in.ID, true)
		if err != nil {
			return nil, err
		}
		local, err := validate.MailLocal(in.Body.Local)
		if err != nil {
			return nil, apiErr(http.StatusUnprocessableEntity, err.Error())
		}
		hash, err := s.mailPassword(ctx, in.Body.Password, local+"@"+d.Name)
		if err != nil {
			return nil, err
		}
		quota := in.Body.QuotaMB
		if quota == 0 {
			quota = DefaultMailQuotaMB
		}
		var m sqlc.Mailbox
		err = s.mailTx(ctx, a.ID, func(q *sqlc.Queries) error {
			if n, err := q.CountAccountMailboxes(ctx, a.ID); err != nil {
				return err
			} else if n >= limits.Parse(a.Limits).MaxMailboxes() {
				return apiErr(http.StatusConflict, "mailbox_limit")
			}
			var err error
			m, err = q.CreateMailbox(ctx, sqlc.CreateMailboxParams{DomainID: d.ID, Local: local, PasswordHash: hash, QuotaMb: int32(quota)}) // #nosec G115 -- 1..102400
			return err
		}, nil)
		s.auditDB(ctx, a, "mail.mailbox.create", "mailbox", m.ID, err, map[string]any{"address": local + "@" + d.Name, "quota_mb": quota})
		if err != nil {
			return nil, err
		}
		return &boxOut{Body: toMailbox(m, d.Name)}, nil
	})

	type boxIn struct {
		ID uuid.UUID `path:"id"`
	}
	load := func(ctx context.Context, id uuid.UUID) (sqlc.Mailbox, sqlc.MailDomain, sqlc.HostingAccount, *reqctx.Principal, error) {
		if _, err := s.active(ctx); err != nil {
			return sqlc.Mailbox{}, sqlc.MailDomain{}, sqlc.HostingAccount{}, nil, err
		}
		m, err := s.Q.GetMailbox(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return m, sqlc.MailDomain{}, sqlc.HostingAccount{}, nil, errNotFound()
		} else if err != nil {
			return m, sqlc.MailDomain{}, sqlc.HostingAccount{}, nil, errInternal()
		}
		d, a, p, err := s.loadMailDomainFor(ctx, m.DomainID, true)
		return m, d, a, p, err
	}

	type updateIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Password string `json:"password,omitempty" maxLength:"512" doc:"Empty keeps the current one; a new one signs the mailbox out everywhere"`
			QuotaMB  int    `json:"quota_mb" minimum:"1" maximum:"102400"`
			Enabled  bool   `json:"enabled"`
		}
	}
	huma.Register(s.api, op("updateMailbox", http.MethodPut, "/api/v1/mail/mailboxes/{id}", "Change a mailbox's password, size or whether it may sign in", tags, false),
		func(ctx context.Context, in *updateIn) (*boxOut, error) {
			m, d, a, _, err := load(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			var hash *string
			if in.Body.Password != "" {
				h, err := s.mailPassword(ctx, in.Body.Password, m.Local+"@"+d.Name)
				if err != nil {
					return nil, err
				}
				hash = &h
			}
			err = s.mailTx(ctx, a.ID, func(q *sqlc.Queries) error {
				var err error
				m, err = q.UpdateMailbox(ctx, sqlc.UpdateMailboxParams{ID: in.ID, PasswordHash: hash, QuotaMb: int32(in.Body.QuotaMB), Enabled: in.Body.Enabled}) // #nosec G115 -- 1..102400
				return err
			}, nil)
			s.auditDB(ctx, a, "mail.mailbox.update", "mailbox", in.ID, err, map[string]any{
				"address": m.Local + "@" + d.Name, "quota_mb": in.Body.QuotaMB, "enabled": in.Body.Enabled, "password_changed": hash != nil,
			})
			if err != nil {
				return nil, err
			}
			return &boxOut{Body: toMailbox(m, d.Name)}, nil
		})

	huma.Register(s.api, op("deleteMailbox", http.MethodDelete, "/api/v1/mail/mailboxes/{id}", "Delete a mailbox and all its mail (needs a recent sign-in)", tags, false),
		func(ctx context.Context, in *boxIn) (*struct{}, error) {
			m, d, a, p, err := load(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if err := s.requireReauth(p); err != nil {
				return nil, err
			}
			err = s.mailTx(ctx, a.ID, func(q *sqlc.Queries) error { return q.DeleteMailbox(ctx, m.ID) },
				func() error { return s.Agent.MailRemoveData(ctx, mailAgentAccount(a), d.Name, m.Local) })
			s.auditDB(ctx, a, "mail.mailbox.delete", "mailbox", m.ID, err, map[string]any{"address": m.Local + "@" + d.Name})
			return nil, err
		})

	type restoreIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			SnapshotID string `json:"snapshot_id" maxLength:"36" doc:"The id of one of the account's backup snapshots"`
		}
	}
	type jobOut struct {
		Body struct {
			Job jobBody `json:"job"`
		}
	}
	ro := op("restoreMailbox", http.MethodPost, "/api/v1/mail/mailboxes/{id}/restore", "Bring a mailbox's mail back from a snapshot, into a new folder of the mailbox", tags, false)
	ro.DefaultStatus = http.StatusAccepted
	huma.Register(s.api, ro, func(ctx context.Context, in *restoreIn) (*jobOut, error) {
		m, d, a, p, err := load(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		sid, err := uuid.Parse(in.Body.SnapshotID)
		if err != nil {
			return nil, errNotFound()
		}
		snap, sa, _, err := s.loadSnapshotFor(ctx, sid, true)
		if err != nil {
			return nil, err
		}
		if sa.ID != a.ID {
			return nil, errNotFound()
		}
		if !s.backupsAvailable(ctx) {
			return nil, apiErr(http.StatusServiceUnavailable, "backups_unavailable")
		}
		if _, err := s.snapshotRepo(ctx, a, snap); err != nil {
			return nil, err
		}
		job, err := s.Jobs.EnqueueMailboxRestore(ctx, p.UserID, a.ID, snap.ID, m.ID)
		if err != nil {
			return nil, errInternal()
		}
		s.auditDB(ctx, a, "mail.mailbox.restore", "mailbox", m.ID, nil, map[string]any{
			"address": m.Local + "@" + d.Name, "snapshot": snap.SnapshotID, "job_id": job.ID.String(),
		})
		o := &jobOut{}
		o.Body.Job = toJobBody(job)
		return o, nil
	})
}

func mailTargets(in []string) ([]string, error) {
	out := []string{}
	for _, t := range in {
		t, err := validate.MailTarget(t)
		if err != nil {
			return nil, apiErr(http.StatusUnprocessableEntity, err.Error())
		}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil, apiErr(http.StatusUnprocessableEntity, validate.ErrMailTarget.Error())
	}
	return out, nil
}

func (s *Server) registerMailAliases(tags []string) {
	type aliasOut struct{ Body mailAliasBody }
	type createIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Local        string   `json:"local" minLength:"1" maxLength:"64" example:"info" doc:"* for every address without a mailbox or alias of its own"`
			Destinations []string `json:"destinations" maxItems:"20" doc:"Full addresses. For a mailbox's own address, list it too to keep a copy there"`
		}
	}
	o := op("createMailAlias", http.MethodPost, "/api/v1/mail/domains/{id}/aliases", "Add an alias or forwarder", tags, false)
	o.DefaultStatus = http.StatusCreated
	huma.Register(s.api, o, func(ctx context.Context, in *createIn) (*aliasOut, error) {
		d, a, _, err := s.loadMailDomainFor(ctx, in.ID, true)
		if err != nil {
			return nil, err
		}
		local := strings.TrimSpace(in.Body.Local)
		if local != "*" {
			if local, err = validate.MailLocal(local); err != nil {
				return nil, apiErr(http.StatusUnprocessableEntity, err.Error())
			}
		}
		to, err := mailTargets(in.Body.Destinations)
		if err != nil {
			return nil, err
		}
		var l sqlc.MailAlias
		err = s.mailTx(ctx, a.ID, func(q *sqlc.Queries) error {
			if n, err := q.CountAccountMailAliases(ctx, a.ID); err != nil {
				return err
			} else if n >= MaxMailAliases {
				return apiErr(http.StatusConflict, "mail_alias_limit")
			}
			var err error
			l, err = q.CreateMailAlias(ctx, sqlc.CreateMailAliasParams{DomainID: d.ID, Local: local, Destinations: to})
			return err
		}, nil)
		s.auditDB(ctx, a, "mail.alias.create", "mail_alias", l.ID, err, map[string]any{"address": local + "@" + d.Name, "destinations": to})
		if err != nil {
			return nil, err
		}
		return &aliasOut{Body: toMailAlias(l)}, nil
	})

	type aliasIn struct {
		ID uuid.UUID `path:"id"`
	}
	load := func(ctx context.Context, id uuid.UUID) (sqlc.MailAlias, sqlc.MailDomain, sqlc.HostingAccount, error) {
		if _, err := s.active(ctx); err != nil {
			return sqlc.MailAlias{}, sqlc.MailDomain{}, sqlc.HostingAccount{}, err
		}
		l, err := s.Q.GetMailAlias(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return l, sqlc.MailDomain{}, sqlc.HostingAccount{}, errNotFound()
		} else if err != nil {
			return l, sqlc.MailDomain{}, sqlc.HostingAccount{}, errInternal()
		}
		d, a, _, err := s.loadMailDomainFor(ctx, l.DomainID, true)
		return l, d, a, err
	}

	type updateIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Destinations []string `json:"destinations" maxItems:"20"`
		}
	}
	huma.Register(s.api, op("updateMailAlias", http.MethodPut, "/api/v1/mail/aliases/{id}", "Change where an alias sends to", tags, false),
		func(ctx context.Context, in *updateIn) (*aliasOut, error) {
			l, d, a, err := load(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			to, err := mailTargets(in.Body.Destinations)
			if err != nil {
				return nil, err
			}
			err = s.mailTx(ctx, a.ID, func(q *sqlc.Queries) error {
				var err error
				l, err = q.UpdateMailAlias(ctx, sqlc.UpdateMailAliasParams{ID: in.ID, Destinations: to})
				return err
			}, nil)
			s.auditDB(ctx, a, "mail.alias.update", "mail_alias", in.ID, err, map[string]any{"address": l.Local + "@" + d.Name, "destinations": to})
			if err != nil {
				return nil, err
			}
			return &aliasOut{Body: toMailAlias(l)}, nil
		})

	huma.Register(s.api, op("deleteMailAlias", http.MethodDelete, "/api/v1/mail/aliases/{id}", "Delete an alias", tags, false),
		func(ctx context.Context, in *aliasIn) (*struct{}, error) {
			l, d, a, err := load(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			err = s.mailTx(ctx, a.ID, func(q *sqlc.Queries) error { return q.DeleteMailAlias(ctx, l.ID) }, nil)
			s.auditDB(ctx, a, "mail.alias.delete", "mail_alias", l.ID, err, map[string]any{"address": l.Local + "@" + d.Name})
			return nil, err
		})
}
