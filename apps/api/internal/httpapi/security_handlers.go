package httpapi

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/netip"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// Security centre (PLAN P3-D4, P3-D7, Phase 3 step 5): the checklist, the
// firewall and its blocked addresses, and sign-in activity. Admins only.

// MaxFirewallBlocks is how many blocked addresses the firewall holds.
const MaxFirewallBlocks = 10_000

type securityCheck struct {
	ID     string   `json:"id" enum:"admins_mfa,firewall,ssh_root_login,ssh_password_auth,updates,reboot,certificates,backups,malware,crowdsec"`
	Status string   `json:"status" enum:"pass,warn,fail,unknown"`
	Count  int64    `json:"count" doc:"How many things need attention (admins, updates, certificates, accounts)"`
	Value  string   `json:"value,omitempty" doc:"The setting found, e.g. sshd's PermitRootLogin"`
	Items  []string `json:"items,omitempty" doc:"What needs attention, e.g. admin emails"`
}

type securityOverview struct {
	Score  int             `json:"score" doc:"Passed checks out of those that could be checked, 0-100"`
	Passed int             `json:"passed"`
	Total  int             `json:"total" doc:"Checks that could be made (unknown ones are left out)"`
	Checks []securityCheck `json:"checks"`
}

type firewallBlockBody struct {
	ID        uuid.UUID  `json:"id"`
	Address   string     `json:"address" example:"203.0.113.0/24"`
	Reason    string     `json:"reason"`
	ExpiresAt *time.Time `json:"expires_at,omitempty" doc:"When the block lifts; absent for permanent blocks"`
	CreatedAt time.Time  `json:"created_at"`
	CreatedBy string     `json:"created_by,omitempty"`
}

type firewallBody struct {
	Available      bool                `json:"available" doc:"False when the agent does not manage a firewall (--firewall unset)"`
	Enabled        bool                `json:"enabled"`
	Active         bool                `json:"active" doc:"The agent's table exists right now"`
	TCPPorts       []int32             `json:"tcp_ports"`
	UDPPorts       []int32             `json:"udp_ports"`
	AlwaysTCPPorts []int32             `json:"always_tcp_ports" doc:"Open whatever the settings say: SSH, 80 and 443, and the mail ports when this server handles mail"`
	AppliedAt      *time.Time          `json:"applied_at,omitempty"`
	ApplyError     string              `json:"apply_error,omitempty"`
	Blocks         []firewallBlockBody `json:"blocks"`
	BlockLimit     int                 `json:"block_limit"`
}

type signInBody struct {
	ID        uuid.UUID `json:"id"`
	At        time.Time `json:"at"`
	Email     string    `json:"email"`
	IP        string    `json:"ip,omitempty"`
	UserAgent string    `json:"user_agent"`
	Method    string    `json:"method" enum:"password,passkey,totp,backup_code"`
	Result    string    `json:"result" enum:"success,mfa_required,bad_credentials,bad_mfa,locked,disabled,rate_limited"`
}

type failedIPBody struct {
	IP       string    `json:"ip"`
	Attempts int64     `json:"attempts"`
	LastAt   time.Time `json:"last_at"`
	Blocked  bool      `json:"blocked" doc:"Already inside a blocked address or network"`
}

func toBlockBody(r sqlc.ListFirewallBlocksRow) firewallBlockBody {
	b := firewallBlockBody{ID: r.ID, Address: r.Cidr, Reason: r.Reason, ExpiresAt: r.ExpiresAt, CreatedAt: r.CreatedAt}
	if r.CreatedByEmail != nil {
		b.CreatedBy = *r.CreatedByEmail
	}
	return b
}

func (s *Server) securityAdmin(ctx context.Context, write bool) (*reqctx.Principal, error) {
	action := authz.SecurityRead
	if write {
		action = authz.SecurityWrite
	}
	p, err := s.authorize(ctx, action, authz.Resource{}, "security", "")
	if err != nil {
		return nil, err
	}
	if write {
		if err := s.limit(ctx, ratelimit.SecurityPerUser, p.UserID.String()); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (s *Server) firewallErr(err error) error {
	var he huma.StatusError
	switch {
	case err == nil || errors.As(err, &he):
		return err
	case isUniqueViolation(err):
		return apiErr(http.StatusConflict, "block_exists")
	}
	switch code := agentclient.ErrorCode(err); code {
	case "firewall_unavailable":
		return apiErr(http.StatusServiceUnavailable, code)
	case "invalid_firewall_request":
		return apiErr(http.StatusUnprocessableEntity, code)
	case "firewall_failed", "agent_unavailable":
		return apiErr(http.StatusBadGateway, code)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		s.Log.Error("firewall", "err", err)
	}
	return errInternal()
}

// firewallTx runs fn with the settings row locked, then rebuilds the
// agent's table from the rows; if the agent refuses, nothing is stored.
func (s *Server) firewallTx(ctx context.Context, fn func(q *sqlc.Queries, st sqlc.FirewallSetting) (sqlc.FirewallSetting, error)) error {
	if s.Agent == nil {
		return apiErr(http.StatusServiceUnavailable, "firewall_unavailable")
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := s.Q.WithTx(tx)
		st, err := q.LockFirewallSettings(ctx)
		if err != nil {
			return err
		}
		if st, err = fn(q, st); err != nil {
			return err
		}
		return jobs.ApplyFirewall(ctx, q, s.Agent, st)
	})
	return s.firewallErr(err)
}

func (s *Server) firewallState(ctx context.Context) (*firewallBody, error) {
	st, err := s.Q.GetFirewallSettings(ctx)
	if err != nil {
		return nil, errInternal()
	}
	rows, err := s.Q.ListFirewallBlocks(ctx)
	if err != nil {
		return nil, errInternal()
	}
	b := &firewallBody{
		Enabled: st.Enabled, TCPPorts: st.TcpPorts, UDPPorts: st.UdpPorts, AppliedAt: st.AppliedAt,
		AlwaysTCPPorts: []int32{22, 80, 443}, Blocks: make([]firewallBlockBody, 0, len(rows)), BlockLimit: MaxFirewallBlocks,
	}
	if st.ApplyError != nil {
		b.ApplyError = *st.ApplyError
	}
	for _, r := range rows {
		b.Blocks = append(b.Blocks, toBlockBody(r))
	}
	if s.Agent != nil {
		if fs, err := s.Agent.FirewallStatus(ctx); err == nil {
			b.Available, b.Active = true, fs.GetActive()
			b.AlwaysTCPPorts = b.AlwaysTCPPorts[:0]
			for _, p := range fs.GetAlwaysTcpPorts() {
				b.AlwaysTCPPorts = append(b.AlwaysTCPPorts, int32(min(p, math.MaxInt32))) // #nosec G115 -- capped
			}
		}
	}
	return b, nil
}

func (s *Server) securityOverview(ctx context.Context) (*securityOverview, error) {
	o := &securityOverview{}
	add := func(c securityCheck) {
		o.Checks = append(o.Checks, c)
		if c.Status != "unknown" {
			o.Total++
			if c.Status == "pass" {
				o.Passed++
			}
		}
	}
	admins, err := s.Q.AdminsWithoutMFA(ctx)
	if err != nil {
		return nil, errInternal()
	}
	c := securityCheck{ID: "admins_mfa", Status: "pass", Items: make([]string, 0, len(admins))}
	for _, a := range admins {
		c.Count = a.Total
		c.Items = append(c.Items, a.Email)
	}
	if len(admins) > 0 {
		c.Status = "fail"
	}
	add(c)

	fw, err := s.firewallState(ctx)
	if err != nil {
		return nil, err
	}
	c = securityCheck{ID: "firewall", Status: "unknown"}
	switch {
	case !fw.Available:
	case fw.Enabled && fw.Active && fw.ApplyError == "":
		c.Status = "pass"
	case fw.Enabled:
		c.Status, c.Value = "fail", fw.ApplyError
	default:
		c.Status = "warn"
	}
	add(c)

	var chk *agentv1.SecurityChecksResponse
	if s.Agent != nil {
		if r, err := s.Agent.SecurityChecks(ctx); err == nil {
			chk = r
		}
	}
	root := securityCheck{ID: "ssh_root_login", Status: "unknown"}
	pw := securityCheck{ID: "ssh_password_auth", Status: "unknown"}
	up := securityCheck{ID: "updates", Status: "unknown"}
	rb := securityCheck{ID: "reboot", Status: "unknown"}
	if chk != nil {
		if v := chk.GetSshPermitRootLogin(); v != "" {
			root.Value, root.Status = v, "pass"
			if v == "yes" {
				root.Status = "fail"
			}
		}
		if chk.SshPasswordAuthentication != nil {
			pw.Status = "pass"
			if chk.GetSshPasswordAuthentication() {
				pw.Status, pw.Value = "warn", "yes"
			}
		}
		if n := chk.GetPendingUpdates(); n >= 0 {
			up.Count, up.Status = int64(n), "pass"
			switch {
			case chk.GetPendingSecurityUpdates() > 0:
				up.Status, up.Value = "fail", "security"
				up.Count = int64(chk.GetPendingSecurityUpdates())
			case n > 0:
				up.Status = "warn"
			}
		}
		rb.Status = "pass"
		if chk.GetRebootRequired() {
			rb.Status = "warn"
		}
	}
	add(root)
	add(pw)
	add(up)
	add(rb)

	cp, err := s.Q.CertificateProblems(ctx)
	if err != nil {
		return nil, errInternal()
	}
	c = securityCheck{ID: "certificates", Status: "pass", Count: cp.Expiring + cp.Failed}
	if c.Count > 0 {
		c.Status = "warn"
	}
	add(c)

	c = securityCheck{ID: "backups", Status: "unknown"}
	if s.backupsAvailable(ctx) {
		bp, err := s.Q.BackupProblems(ctx)
		if err != nil {
			return nil, errInternal()
		}
		c.Status, c.Count = "pass", bp.Off+bp.Failing+bp.Stale
		if bp.Failing > 0 {
			c.Status, c.Count = "fail", bp.Failing
		} else if c.Count > 0 {
			c.Status = "warn"
		}
	}
	add(c)

	// CrowdSec: decisions count for nothing without a bouncer to enforce them.
	c = securityCheck{ID: "crowdsec", Status: "unknown"}
	if s.crowdSecAvailable(ctx) {
		if res, err := s.Agent.CrowdSecStatus(ctx); err == nil {
			c.Status, c.Count = "pass", int64(len(res.GetDecisions()))
			if res.GetBouncers() == 0 {
				c.Status = "warn"
			}
		}
	}
	add(c)

	c = securityCheck{ID: "malware", Status: "unknown"}
	if s.malwareAvailable(ctx) {
		m, err := s.Q.OpenMalwareFindings(ctx)
		if err != nil {
			return nil, errInternal()
		}
		c.Status, c.Count = "pass", m.Accounts
		if m.Findings > 0 {
			c.Status = "fail"
		}
	}
	add(c)
	if o.Total > 0 {
		o.Score = o.Passed * 100 / o.Total
	}
	return o, nil
}

func (s *Server) registerSecurity() {
	tags := []string{"security"}
	type overviewOut struct{ Body securityOverview }
	huma.Register(s.api, op("getSecurityOverview", http.MethodGet, "/api/v1/security/overview", "The security checklist", tags, false),
		func(ctx context.Context, _ *struct{}) (*overviewOut, error) {
			if _, err := s.securityAdmin(ctx, false); err != nil {
				return nil, err
			}
			o, err := s.securityOverview(ctx)
			if err != nil {
				return nil, err
			}
			return &overviewOut{Body: *o}, nil
		})

	type firewallOut struct{ Body firewallBody }
	huma.Register(s.api, op("getFirewall", http.MethodGet, "/api/v1/security/firewall", "The firewall's settings and blocked addresses", tags, false),
		func(ctx context.Context, _ *struct{}) (*firewallOut, error) {
			if _, err := s.securityAdmin(ctx, false); err != nil {
				return nil, err
			}
			b, err := s.firewallState(ctx)
			if err != nil {
				return nil, err
			}
			return &firewallOut{Body: *b}, nil
		})

	type updateIn struct {
		Body struct {
			Enabled  bool  `json:"enabled"`
			TCPPorts []int `json:"tcp_ports" maxItems:"100" doc:"Besides SSH, 80 and 443, which are always open"`
			UDPPorts []int `json:"udp_ports" maxItems:"100"`
		}
	}
	huma.Register(s.api, op("updateFirewall", http.MethodPut, "/api/v1/security/firewall", "Turn the firewall on or off and set its open ports (needs a recent sign-in)", tags, false),
		func(ctx context.Context, in *updateIn) (*firewallOut, error) {
			p, err := s.securityAdmin(ctx, true)
			if err != nil {
				return nil, err
			}
			if err := s.requireReauth(p); err != nil {
				return nil, err
			}
			tcp, err := validate.FirewallPorts(in.Body.TCPPorts)
			if err != nil {
				return nil, apiErr(http.StatusUnprocessableEntity, "invalid_ports")
			}
			udp, err := validate.FirewallPorts(in.Body.UDPPorts)
			if err != nil {
				return nil, apiErr(http.StatusUnprocessableEntity, "invalid_ports")
			}
			var old sqlc.FirewallSetting
			err = s.firewallTx(ctx, func(q *sqlc.Queries, st sqlc.FirewallSetting) (sqlc.FirewallSetting, error) {
				old = st
				return q.UpdateFirewallSettings(ctx, sqlc.UpdateFirewallSettingsParams{Enabled: in.Body.Enabled, TcpPorts: tcp, UdpPorts: udp})
			})
			result := audit.Success
			if err != nil {
				result = audit.Error
			}
			_ = s.Audit.Write(ctx, audit.Entry{Action: "security.firewall.update", TargetType: "firewall", Result: result, Metadata: map[string]any{
				"enabled": in.Body.Enabled, "was_enabled": old.Enabled, "tcp_ports": tcp, "udp_ports": udp,
				"old_tcp_ports": old.TcpPorts, "old_udp_ports": old.UdpPorts,
			}})
			if err != nil {
				return nil, err
			}
			b, err := s.firewallState(ctx)
			if err != nil {
				return nil, err
			}
			return &firewallOut{Body: *b}, nil
		})

	type blockIn struct {
		Body struct {
			Address string `json:"address" minLength:"1" maxLength:"64" example:"203.0.113.7" doc:"An IPv4 or IPv6 address, or a network such as 198.51.100.0/24"`
			Reason  string `json:"reason,omitempty" maxLength:"200"`
			Hours   int    `json:"hours,omitempty" minimum:"0" maximum:"8760" doc:"Lift the block after this many hours; 0 keeps it until removed"`
		}
	}
	type blockOut struct{ Body firewallBlockBody }
	created := op("createFirewallBlock", http.MethodPost, "/api/v1/security/firewall/blocks", "Block an address or network", tags, false)
	created.DefaultStatus = http.StatusCreated
	huma.Register(s.api, created, func(ctx context.Context, in *blockIn) (*blockOut, error) {
		p, err := s.securityAdmin(ctx, true)
		if err != nil {
			return nil, err
		}
		pfx, err := validate.FirewallBlock(in.Body.Address)
		if errors.Is(err, validate.ErrBlockWide) {
			return nil, apiErr(http.StatusUnprocessableEntity, "block_too_wide")
		} else if err != nil {
			return nil, apiErr(http.StatusUnprocessableEntity, "invalid_block")
		}
		// Never lock out the admin doing it, or the server itself.
		if ip := reqctx.From(ctx).IP; ip.IsValid() && pfx.Contains(ip.Unmap()) {
			return nil, apiErr(http.StatusConflict, "block_self")
		}
		for _, a := range s.Cfg.ServerIPs {
			if pfx.Contains(a.Unmap()) {
				return nil, apiErr(http.StatusConflict, "block_server")
			}
		}
		var expires *time.Time
		if in.Body.Hours > 0 {
			t := s.now().Add(time.Duration(in.Body.Hours) * time.Hour)
			expires = &t
		}
		var row sqlc.CreateFirewallBlockRow
		err = s.firewallTx(ctx, func(q *sqlc.Queries, st sqlc.FirewallSetting) (sqlc.FirewallSetting, error) {
			n, err := q.CountFirewallBlocks(ctx)
			if err != nil {
				return st, err
			}
			if n >= MaxFirewallBlocks {
				return st, apiErr(http.StatusConflict, "block_limit_reached")
			}
			row, err = q.CreateFirewallBlock(ctx, sqlc.CreateFirewallBlockParams{Cidr: pfx.String(), Reason: in.Body.Reason, CreatedBy: &p.UserID, ExpiresAt: expires})
			return st, err
		})
		result := audit.Success
		if err != nil {
			result = audit.Error
		}
		_ = s.Audit.Write(ctx, audit.Entry{Action: "security.block.create", TargetType: "firewall_block", TargetID: row.ID.String(), Result: result,
			Metadata: map[string]any{"address": pfx.String(), "reason": in.Body.Reason, "hours": in.Body.Hours}})
		if err != nil {
			return nil, err
		}
		email := ""
		if u, err := s.Q.GetUserByID(ctx, p.UserID); err == nil {
			email = u.Email
		}
		return &blockOut{Body: firewallBlockBody{ID: row.ID, Address: row.Cidr, Reason: row.Reason, ExpiresAt: row.ExpiresAt, CreatedAt: row.CreatedAt, CreatedBy: email}}, nil
	})

	type idIn struct {
		ID uuid.UUID `path:"id"`
	}
	del := op("deleteFirewallBlock", http.MethodDelete, "/api/v1/security/firewall/blocks/{id}", "Lift a block", tags, false)
	del.DefaultStatus = http.StatusNoContent
	huma.Register(s.api, del, func(ctx context.Context, in *idIn) (*struct{}, error) {
		if _, err := s.securityAdmin(ctx, true); err != nil {
			return nil, err
		}
		var cidr string
		err := s.firewallTx(ctx, func(q *sqlc.Queries, st sqlc.FirewallSetting) (sqlc.FirewallSetting, error) {
			var err error
			cidr, err = q.DeleteFirewallBlock(ctx, in.ID)
			if errors.Is(err, pgx.ErrNoRows) {
				return st, errNotFound()
			}
			return st, err
		})
		if err != nil {
			return nil, err
		}
		_ = s.Audit.Write(ctx, audit.Entry{Action: "security.block.delete", TargetType: "firewall_block", TargetID: in.ID.String(), Result: audit.Success,
			Metadata: map[string]any{"address": cidr}})
		return nil, nil //nolint:nilnil // 204
	})

	type signInsIn struct {
		Failed bool `query:"failed" doc:"Only failed attempts"`
	}
	type signInsOut struct {
		Body struct {
			Succeeded24h int64          `json:"succeeded_24h"`
			Failed24h    int64          `json:"failed_24h"`
			TopFailedIPs []failedIPBody `json:"top_failed_ips" doc:"Most failed attempts in the last 24 hours"`
			Events       []signInBody   `json:"events" doc:"Newest first, at most 100"`
		}
	}
	huma.Register(s.api, op("listSignIns", http.MethodGet, "/api/v1/security/sign-ins", "Recent panel sign-ins and failed attempts, all users", tags, false),
		func(ctx context.Context, in *signInsIn) (*signInsOut, error) {
			if _, err := s.securityAdmin(ctx, false); err != nil {
				return nil, err
			}
			counts, err := s.Q.SignInCounts(ctx)
			if err != nil {
				return nil, errInternal()
			}
			top, err := s.Q.TopFailedSignInIPs(ctx)
			if err != nil {
				return nil, errInternal()
			}
			events, err := s.Q.RecentSignIns(ctx, in.Failed)
			if err != nil {
				return nil, errInternal()
			}
			blocks, err := s.Q.ActiveBlockCIDRs(ctx)
			if err != nil {
				return nil, errInternal()
			}
			var pfxs []netip.Prefix
			for _, b := range blocks {
				if p, err := netip.ParsePrefix(b); err == nil {
					pfxs = append(pfxs, p)
				}
			}
			o := &signInsOut{}
			o.Body.Succeeded24h, o.Body.Failed24h = counts.Succeeded, counts.Failed
			o.Body.TopFailedIPs = make([]failedIPBody, 0, len(top))
			for _, t := range top {
				f := failedIPBody{IP: t.Ip.Unmap().String(), Attempts: t.Attempts, LastAt: t.LastAt}
				for _, p := range pfxs {
					if p.Contains(t.Ip.Unmap()) {
						f.Blocked = true
						break
					}
				}
				o.Body.TopFailedIPs = append(o.Body.TopFailedIPs, f)
			}
			o.Body.Events = make([]signInBody, 0, len(events))
			for _, e := range events {
				b := signInBody{ID: e.ID, At: e.CreatedAt, Email: e.Email, UserAgent: e.UserAgent, Method: e.Method, Result: e.Result}
				if e.Ip != nil {
					b.IP = e.Ip.Unmap().String()
				}
				o.Body.Events = append(o.Body.Events, b)
			}
			return o, nil
		})
}
