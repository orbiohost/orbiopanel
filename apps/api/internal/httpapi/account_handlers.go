package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/limits"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
)

type accountOwner struct {
	ID    uuid.UUID `json:"id"`
	Email string    `json:"email"`
	Name  string    `json:"name"`
}

type accountBody struct {
	ID            uuid.UUID    `json:"id"`
	Name          string       `json:"name"`
	LinuxUser     string       `json:"linux_user" doc:"The account's Linux user on the server"`
	LinuxUID      int32        `json:"linux_uid"`
	Status        string       `json:"status" enum:"provisioning,active,suspended,deleting,error"`
	DesiredStatus string       `json:"desired_status" enum:"active,suspended,deleted"`
	LastError     string       `json:"last_error,omitempty" doc:"Stable error code from the last failed change"`
	PHPDefault    string       `json:"php_default" example:"8.4" doc:"PHP version for new sites in this account"`
	RuntimeState  string       `json:"runtime_state,omitempty" example:"running" doc:"Web server container state when last checked; empty before the first apply"`
	PackageID     *uuid.UUID   `json:"package_id,omitempty"`
	PackageName   string       `json:"package_name,omitempty" doc:"Only in lists"`
	OwnLimits     bool         `json:"own_limits" doc:"Has no package but keeps the limits of one it had"`
	Held          bool         `json:"held" doc:"Suspended by an administrator: its reseller cannot resume or delete it"`
	Owner         accountOwner `json:"owner"`
	CreatedAt     time.Time    `json:"created_at"`
	UpdatedAt     time.Time    `json:"updated_at"`
}

func toAccountBody(a sqlc.HostingAccount, owner accountOwner) accountBody {
	b := accountBody{
		ID: a.ID, Name: a.Name, LinuxUser: "h_" + a.Name, LinuxUID: a.LinuxUid,
		Status: a.Status, DesiredStatus: a.DesiredStatus, PHPDefault: a.PhpDefault, PackageID: a.PackageID, Owner: owner, Held: a.Held,
		OwnLimits: a.PackageID == nil && limits.Parse(a.Limits) != (limits.Limits{}),
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
	if a.LastError != nil {
		b.LastError = *a.LastError
	}
	if a.RuntimeState != nil {
		b.RuntimeState = *a.RuntimeState
	}
	return b
}

// accountChange is returned by every endpoint that starts a background change.
type accountChange struct {
	Body struct {
		Account accountBody `json:"account"`
		Job     jobBody     `json:"job"`
	}
}

// loadAccountFor fetches an account and checks the caller may perform action on it.
// Callers that may not even read it get 404, so existence is not revealed.
func (s *Server) loadAccountFor(ctx context.Context, id uuid.UUID, action authz.Action) (sqlc.HostingAccount, accountOwner, error) {
	if _, err := s.active(ctx); err != nil {
		return sqlc.HostingAccount{}, accountOwner{}, err
	}
	a, err := s.Q.GetHostingAccount(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, accountOwner{}, errNotFound()
	} else if err != nil {
		return a, accountOwner{}, errInternal()
	}
	u, err := s.Q.GetUserByID(ctx, a.OwnerID)
	if err != nil {
		return a, accountOwner{}, errInternal()
	}
	res := authz.Resource{OwnerID: &a.OwnerID, OwnerParentID: u.ParentID}
	if _, err := s.authorize(ctx, authz.AccountRead, res, "hosting_account", id.String()); err != nil {
		return a, accountOwner{}, err
	}
	if action != authz.AccountRead {
		if _, err := s.authorize(ctx, action, res, "hosting_account", id.String()); err != nil {
			return a, accountOwner{}, errForbidden()
		}
	}
	return a, accountOwner{ID: u.ID, Email: u.Email, Name: u.Name}, nil
}

// transition starts a change if the account is in one of the from statuses
// and queues the job that carries it out. held, when given, is whether an
// administrator now keeps the account suspended; others never touch an
// account that is.
func (s *Server) transition(ctx context.Context, a sqlc.HostingAccount, owner accountOwner, auditAction, status, desired string, held *bool, from ...string) (*accountChange, error) {
	p, err := s.active(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.limit(ctx, ratelimit.ExpensivePerUsr, p.UserID.String()); err != nil {
		return nil, err
	}
	admin := hostingAdmin(p)
	if !admin {
		if a.Held {
			return nil, apiErr(http.StatusConflict, "account_held")
		}
		held = nil
	}
	next, err := s.Q.TransitionHostingAccount(ctx, sqlc.TransitionHostingAccountParams{
		ID: a.ID, Status: status, DesiredStatus: desired, FromStatuses: from, Held: held, SkipHeld: !admin,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apiErr(http.StatusConflict, "account_busy")
	} else if err != nil {
		return nil, errInternal()
	}
	job, err := s.Jobs.EnqueueAccountApply(ctx, p.UserID, a.ID)
	if err != nil {
		return nil, errInternal()
	}
	_ = s.Audit.Write(ctx, audit.Entry{Action: auditAction, TargetType: "hosting_account", TargetID: a.ID.String(),
		Metadata: map[string]any{"name": a.Name, "job_id": job.ID.String()}})
	out := &accountChange{}
	out.Body.Account, out.Body.Job = toAccountBody(next, owner), toJobBody(job)
	return out, nil
}

func (s *Server) registerAccounts() {
	type listOut struct {
		Body struct {
			Items []accountBody `json:"items"`
		}
	}
	huma.Register(s.api, op("listAccounts", http.MethodGet, "/api/v1/accounts", "List hosting accounts the caller can see", []string{"accounts"}, false),
		func(ctx context.Context, _ *struct{}) (*listOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			o := &listOut{}
			o.Body.Items = []accountBody{}
			add := func(a sqlc.HostingAccount, email, name, pkg string) {
				b := toAccountBody(a, accountOwner{ID: a.OwnerID, Email: email, Name: name})
				b.PackageName = pkg
				o.Body.Items = append(o.Body.Items, b)
			}
			if p.Role == authz.RoleAdmin {
				rows, err := s.Q.ListHostingAccounts(ctx)
				if err != nil {
					return nil, errInternal()
				}
				for _, r := range rows {
					add(r.HostingAccount, r.OwnerEmail, r.OwnerName, r.PackageName)
				}
				return o, nil
			}
			rows, err := s.Q.ListHostingAccountsForUser(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			for _, r := range rows {
				add(r.HostingAccount, r.OwnerEmail, r.OwnerName, r.PackageName)
			}
			return o, nil
		})

	type createIn struct {
		Body struct {
			Name       string `json:"name" pattern:"^[a-z][a-z0-9]{2,15}$" example:"shop1" doc:"3–16 lowercase letters and digits, starting with a letter"`
			OwnerEmail string `json:"owner_email,omitempty" format:"email" maxLength:"254" doc:"Panel user who will own the account; defaults to you"`
			PackageID  string `json:"package_id,omitempty" maxLength:"36" doc:"Package whose limits the account gets; empty for the server's own limits"`
		}
	}
	create := op("createAccount", http.MethodPost, "/api/v1/accounts", "Create a hosting account", []string{"accounts"}, false)
	create.DefaultStatus = http.StatusAccepted
	huma.Register(s.api, create, func(ctx context.Context, in *createIn) (*accountChange, error) {
		p, err := s.authorize(ctx, authz.AccountCreate, authz.Resource{}, "hosting_account", "")
		if err != nil {
			return nil, err
		}
		if err := s.limit(ctx, ratelimit.ExpensivePerUsr, p.UserID.String()); err != nil {
			return nil, err
		}
		ownerID := p.UserID
		if in.Body.OwnerEmail != "" {
			u, err := s.Q.GetUserByEmail(ctx, in.Body.OwnerEmail)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, apiErr(http.StatusUnprocessableEntity, "owner_not_found")
			} else if err != nil {
				return nil, errInternal()
			}
			ownerID = u.ID
		}
		owner, err := s.Q.GetUserByID(ctx, ownerID)
		if err != nil {
			return nil, errInternal()
		}
		var a sqlc.HostingAccount
		err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
			q := s.Q.WithTx(tx)
			if err := q.LockUserChanges(ctx); err != nil {
				return err
			}
			if !hostingAdmin(p) {
				// Again under the lock: the owner may just have left this reseller.
				u, err := q.GetUserByID(ctx, ownerID)
				if err != nil {
					return err
				}
				if u.ID != p.UserID && (u.ParentID == nil || *u.ParentID != p.UserID) {
					return apiErr(http.StatusUnprocessableEntity, "owner_not_found")
				}
			}
			pkg, lim, err := packageFor(ctx, q, p, in.Body.PackageID)
			if err != nil {
				return err
			}
			if err := withinAllowance(ctx, q, p, func(rows []sqlc.ListResellerAccountLimitsRow) []limits.Limits {
				out := make([]limits.Limits, 0, len(rows)+1)
				for _, r := range rows {
					out = append(out, limits.Parse(r.Limits))
				}
				return append(out, limits.Parse(lim))
			}); err != nil {
				return err
			}
			a, err = q.CreateHostingAccount(ctx, sqlc.CreateHostingAccountParams{OwnerID: ownerID, Name: in.Body.Name, PackageID: pkg, Limits: lim})
			return err
		})
		var pgErr *pgconn.PgError
		switch {
		case isAPIError(err):
			return nil, err
		case errors.As(err, &pgErr) && pgErr.Code == "23505":
			return nil, apiErr(http.StatusConflict, "account_name_taken")
		case errors.As(err, &pgErr) && pgErr.Code == "2200H": // sequence exhausted
			return nil, apiErr(http.StatusConflict, "account_limit_reached")
		case err != nil:
			return nil, errInternal()
		}
		job, err := s.Jobs.EnqueueAccountApply(ctx, p.UserID, a.ID)
		if err != nil {
			return nil, errInternal()
		}
		_ = s.Audit.Write(ctx, audit.Entry{Action: "account.create", TargetType: "hosting_account", TargetID: a.ID.String(),
			Metadata: map[string]any{"name": a.Name, "owner_id": ownerID.String(), "package_id": a.PackageID, "job_id": job.ID.String()}})
		out := &accountChange{}
		out.Body.Account = toAccountBody(a, accountOwner{ID: owner.ID, Email: owner.Email, Name: owner.Name})
		out.Body.Job = toJobBody(job)
		return out, nil
	})

	type idIn struct {
		ID uuid.UUID `path:"id"`
	}
	type oneOut struct{ Body accountBody }
	huma.Register(s.api, op("getAccount", http.MethodGet, "/api/v1/accounts/{id}", "Get a hosting account", []string{"accounts"}, false),
		func(ctx context.Context, in *idIn) (*oneOut, error) {
			a, owner, err := s.loadAccountFor(ctx, in.ID, authz.AccountRead)
			if err != nil {
				return nil, err
			}
			return &oneOut{Body: toAccountBody(a, owner)}, nil
		})

	accepted := func(id, path, summary string) huma.Operation {
		o := op(id, http.MethodPost, path, summary, []string{"accounts"}, false)
		o.DefaultStatus = http.StatusAccepted
		return o
	}
	huma.Register(s.api, accepted("suspendAccount", "/api/v1/accounts/{id}/suspend", "Suspend a hosting account"),
		func(ctx context.Context, in *idIn) (*accountChange, error) {
			a, owner, err := s.loadAccountFor(ctx, in.ID, authz.AccountSuspend)
			if err != nil {
				return nil, err
			}
			held, from := true, []string{jobs.AccountActive, jobs.AccountError}
			if !a.Held {
				// An administrator can take over a reseller's suspension.
				if p, err := s.active(ctx); err == nil && hostingAdmin(p) {
					from = append(from, jobs.AccountSuspended)
				}
			}
			return s.transition(ctx, a, owner, "account.suspend", jobs.AccountProvisioning, jobs.DesireSuspended, &held, from...)
		})
	huma.Register(s.api, accepted("resumeAccount", "/api/v1/accounts/{id}/resume", "Resume a suspended hosting account"),
		func(ctx context.Context, in *idIn) (*accountChange, error) {
			a, owner, err := s.loadAccountFor(ctx, in.ID, authz.AccountSuspend)
			if err != nil {
				return nil, err
			}
			held := false
			return s.transition(ctx, a, owner, "account.resume", jobs.AccountProvisioning, jobs.DesireActive, &held,
				jobs.AccountSuspended, jobs.AccountError)
		})
	huma.Register(s.api, accepted("retryAccount", "/api/v1/accounts/{id}/retry", "Retry the last failed change to a hosting account"),
		func(ctx context.Context, in *idIn) (*accountChange, error) {
			a, owner, err := s.loadAccountFor(ctx, in.ID, authz.AccountSuspend)
			if err != nil {
				return nil, err
			}
			status := jobs.AccountProvisioning
			if a.DesiredStatus == jobs.DesireDeleted {
				// Retrying a delete needs the same checks as starting one.
				if err := s.requireDeleteAllowed(ctx, a); err != nil {
					return nil, err
				}
				status = jobs.AccountDeleting
			}
			return s.transition(ctx, a, owner, "account.retry", status, a.DesiredStatus, nil, jobs.AccountError)
		})

	type deleteIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Confirm string `json:"confirm" maxLength:"16" example:"shop1" doc:"Must equal the account name"`
		}
	}
	del := op("deleteAccount", http.MethodDelete, "/api/v1/accounts/{id}", "Delete a hosting account and all its files", []string{"accounts"}, false)
	del.DefaultStatus = http.StatusAccepted
	huma.Register(s.api, del, func(ctx context.Context, in *deleteIn) (*accountChange, error) {
		a, owner, err := s.loadAccountFor(ctx, in.ID, authz.AccountDelete)
		if err != nil {
			return nil, err
		}
		if err := s.requireDeleteAllowed(ctx, a); err != nil {
			return nil, err
		}
		if in.Body.Confirm != a.Name {
			return nil, apiErr(http.StatusUnprocessableEntity, "confirm_mismatch")
		}
		return s.transition(ctx, a, owner, "account.delete", jobs.AccountDeleting, jobs.DesireDeleted, nil,
			jobs.AccountActive, jobs.AccountSuspended, jobs.AccountError)
	})

	type reconcileOut struct{ Body jobBody }
	rec := op("reconcileAccounts", http.MethodPost, "/api/v1/system/reconcile", "Check every hosting account against the server and repair drift", []string{"system"}, false)
	rec.DefaultStatus = http.StatusAccepted
	huma.Register(s.api, rec, func(ctx context.Context, _ *struct{}) (*reconcileOut, error) {
		p, err := s.authorize(ctx, authz.SystemReconcile, authz.Resource{}, "system", "")
		if err != nil {
			return nil, err
		}
		if err := s.limit(ctx, ratelimit.ExpensivePerUsr, p.UserID.String()); err != nil {
			return nil, err
		}
		j, err := s.Jobs.EnqueueReconcile(ctx, p.UserID)
		if err != nil {
			return nil, errInternal()
		}
		_ = s.Audit.Write(ctx, audit.Entry{Action: "system.reconcile.start", TargetType: "job", TargetID: j.ID.String()})
		return &reconcileOut{Body: toJobBody(j)}, nil
	})
}

// requireDeleteAllowed applies the extra checks for deleting: the delete
// permission and a recent sign-in confirmation (step-up).
func (s *Server) requireDeleteAllowed(ctx context.Context, a sqlc.HostingAccount) error {
	p, err := s.active(ctx)
	if err != nil {
		return err
	}
	u, err := s.Q.GetUserByID(ctx, a.OwnerID)
	if err != nil {
		return errInternal()
	}
	if !authz.Can(p, authz.AccountDelete, authz.Resource{OwnerID: &a.OwnerID, OwnerParentID: u.ParentID}) {
		return errForbidden()
	}
	return s.requireReauth(p)
}
