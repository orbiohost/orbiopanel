package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/limits"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

// Resellers (PLAN §18.4) make packages and hosting accounts within the
// allowance an administrator gives them. Administrators have no allowance,
// and use the server's packages.

// hostingAdmin reports whether p manages hosting for the whole server.
func hostingAdmin(p *reqctx.Principal) bool {
	return authz.Can(p, authz.HostingAdmin, authz.Resource{})
}

// packageOwner is whose packages p works with: nil is the server's.
func packageOwner(p *reqctx.Principal) *uuid.UUID {
	if hostingAdmin(p) {
		return nil
	}
	return &p.UserID
}

// withinAllowance refuses a change that would give out more than the
// reseller p may. change gets the limits of each account as they are and
// changes them. The caller holds LockUserChanges, so changes take turns.
func withinAllowance(ctx context.Context, q *sqlc.Queries, p *reqctx.Principal, change func(rows []sqlc.ListResellerAccountLimitsRow) []limits.Limits) error {
	if hostingAdmin(p) {
		return nil
	}
	u, err := q.GetUserByID(ctx, p.UserID)
	if err != nil {
		return err
	}
	rows, err := q.ListResellerAccountLimits(ctx, p.UserID)
	if err != nil {
		return err
	}
	before := make([]limits.Limits, 0, len(rows))
	for _, r := range rows {
		before = append(before, limits.Parse(r.Limits))
	}
	if code := limits.ParseAllowance(u.ResellerLimits).Check(limits.Sum(before), limits.Sum(change(rows))); code != "" {
		return apiErr(http.StatusConflict, code)
	}
	return nil
}

func (s *Server) registerResellers() {
	type usedBody struct {
		Accounts  int64  `json:"accounts"`
		DiskMB    *int64 `json:"disk_mb,omitempty" doc:"Missing when an account has no disk limit"`
		Sites     int64  `json:"sites"`
		Databases int64  `json:"databases"`
		Mailboxes int64  `json:"mailboxes"`
		Apps      int64  `json:"apps"`
	}
	type out struct {
		Body struct {
			Allowance limits.Allowance `json:"allowance"`
			Given     usedBody         `json:"given" doc:"What the reseller's accounts may use together"`
		}
	}
	answer := func(ctx context.Context, u sqlc.User) (*out, error) {
		rows, err := s.Q.ListResellerAccountLimits(ctx, u.ID)
		if err != nil {
			return nil, errInternal()
		}
		ls := make([]limits.Limits, 0, len(rows))
		for _, r := range rows {
			ls = append(ls, limits.Parse(r.Limits))
		}
		t := limits.Sum(ls)
		o := &out{}
		o.Body.Allowance = limits.ParseAllowance(u.ResellerLimits)
		o.Body.Given = usedBody{Accounts: t.Accounts, Sites: t.Sites, Databases: t.Databases, Mailboxes: t.Mailboxes, Apps: t.Apps}
		if !t.DiskUnlimited() {
			o.Body.Given.DiskMB = &t.DiskMB
		}
		return o, nil
	}
	reseller := func(ctx context.Context, id uuid.UUID, action authz.Action) (sqlc.User, error) {
		p, err := s.authorize(ctx, action, authz.Resource{OwnerID: &id}, "user", id.String())
		if err != nil {
			return sqlc.User{}, err
		}
		if err := s.limit(ctx, ratelimit.UsersPerUser, p.UserID.String()); err != nil {
			return sqlc.User{}, err
		}
		u, err := s.Q.GetUserByID(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && u.Role != authz.RoleReseller) {
			return u, errNotFound()
		} else if err != nil {
			return u, errInternal()
		}
		return u, nil
	}

	tags := []string{"users"}
	huma.Register(s.api, op("getAllowance", http.MethodGet, "/api/v1/users/{id}/allowance", "What a reseller may give out, and has", tags, false),
		func(ctx context.Context, in *userIDIn) (*out, error) {
			u, err := reseller(ctx, in.ID, authz.AllowanceRead)
			if err != nil {
				return nil, err
			}
			return answer(ctx, u)
		})

	type putIn struct {
		ID   uuid.UUID `path:"id"`
		Body limits.Allowance
	}
	huma.Register(s.api, op("setAllowance", http.MethodPut, "/api/v1/users/{id}/allowance", "Set what a reseller may give out; accounts above it stay", tags, false),
		func(ctx context.Context, in *putIn) (*out, error) {
			before, err := reseller(ctx, in.ID, authz.HostingAdmin)
			if err != nil {
				return nil, err
			}
			u, err := s.Q.SetResellerLimits(ctx, sqlc.SetResellerLimitsParams{ID: in.ID, ResellerLimits: in.Body.JSON()})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, errNotFound()
			} else if err != nil {
				return nil, errInternal()
			}
			s.auditUser(ctx, "user.allowance", u, map[string]any{"allowance": in.Body, "allowance_before": limits.ParseAllowance(before.ResellerLimits)})
			return answer(ctx, u)
		})
}
