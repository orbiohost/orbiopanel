package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/limits"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

// Packages (PLAN §18.3): named limits that hosting accounts are given. An
// account's own copy, hosting_accounts.limits, is what everything checks.

type packageBody struct {
	ID        uuid.UUID     `json:"id"`
	Name      string        `json:"name"`
	Limits    limits.Limits `json:"limits"`
	Accounts  int64         `json:"accounts" doc:"Hosting accounts with this package"`
	CreatedAt time.Time     `json:"created_at"`
}

func toPackageBody(p sqlc.Package, accounts int64) packageBody {
	return packageBody{ID: p.ID, Name: p.Name, Limits: limits.Parse(p.Limits), Accounts: accounts, CreatedAt: p.CreatedAt}
}

type packageInput struct {
	Name   string        `json:"name" maxLength:"60"`
	Limits limits.Limits `json:"limits"`
}

// packageAdmin is the check every change to packages starts with.
func (s *Server) packageAdmin(ctx context.Context, id string) (*reqctx.Principal, error) {
	p, err := s.authorize(ctx, authz.PackageManage, authz.Resource{}, "package", id)
	if err != nil {
		return nil, err
	}
	return p, s.limit(ctx, ratelimit.UsersPerUser, p.UserID.String())
}

func packageName(in string) (string, error) {
	name := strings.TrimSpace(in)
	if name == "" || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", apiErr(http.StatusUnprocessableEntity, "invalid_name")
	}
	return name, nil
}

// packageErr turns what went wrong inside a transaction into an answer.
func (s *Server) packageErr(err error) error {
	var pg *pgconn.PgError
	switch {
	case err == nil || isAPIError(err):
		return err
	case errors.Is(err, pgx.ErrNoRows):
		return errNotFound()
	case errors.As(err, &pg) && pg.Code == "23505":
		return apiErr(http.StatusConflict, "package_name_taken")
	case errors.As(err, &pg) && pg.Code == "23503":
		return apiErr(http.StatusConflict, "package_in_use")
	}
	s.Log.Error("packages.change", "err", err)
	return errInternal()
}

// packageFor loads the package p gives an account and locks it against
// changes until the transaction ends; "" means none, which only
// administrators can choose.
func packageFor(ctx context.Context, q *sqlc.Queries, p *reqctx.Principal, id string) (*uuid.UUID, []byte, error) {
	if id == "" && !hostingAdmin(p) {
		return nil, nil, apiErr(http.StatusUnprocessableEntity, "package_required")
	}
	if id == "" {
		return nil, limits.Limits{}.JSON(), nil
	}
	u, err := uuid.Parse(id)
	if err != nil {
		return nil, nil, apiErr(http.StatusUnprocessableEntity, "package_not_found")
	}
	pkg, err := q.GetPackageForShare(ctx, sqlc.GetPackageForShareParams{ID: u, Owner: packageOwner(p)})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, apiErr(http.StatusUnprocessableEntity, "package_not_found")
	}
	return &pkg.ID, pkg.Limits, err
}

func (s *Server) registerPackages() {
	tags := []string{"packages"}
	type listOut struct {
		Body struct {
			Items        []packageBody `json:"items"`
			DiskEnforced bool          `json:"disk_enforced" doc:"Whether the server's file system stops an account at its disk limit; otherwise use is only measured"`
		}
	}
	huma.Register(s.api, op("listPackages", http.MethodGet, "/api/v1/packages", "List packages", tags, false),
		func(ctx context.Context, _ *struct{}) (*listOut, error) {
			p, err := s.authorize(ctx, authz.PackageManage, authz.Resource{}, "package", "")
			if err != nil {
				return nil, err
			}
			rows, err := s.Q.ListPackages(ctx, packageOwner(p))
			if err != nil {
				return nil, errInternal()
			}
			o := &listOut{}
			o.Body.Items = make([]packageBody, 0, len(rows))
			for _, r := range rows {
				o.Body.Items = append(o.Body.Items, toPackageBody(r.Package, r.Accounts))
			}
			if si, err := s.Agent.SystemInfo(ctx); err == nil {
				o.Body.DiskEnforced = si.GetDiskQuota()
			}
			return o, nil
		})

	type createIn struct{ Body packageInput }
	type oneOut struct{ Body packageBody }
	create := op("createPackage", http.MethodPost, "/api/v1/packages", "Create a package", tags, false)
	create.DefaultStatus = http.StatusCreated
	huma.Register(s.api, create, func(ctx context.Context, in *createIn) (*oneOut, error) {
		user, err := s.packageAdmin(ctx, "")
		if err != nil {
			return nil, err
		}
		name, err := packageName(in.Body.Name)
		if err != nil {
			return nil, err
		}
		p, err := s.Q.CreatePackage(ctx, sqlc.CreatePackageParams{Name: name, Limits: in.Body.Limits.JSON(), Owner: packageOwner(user)})
		if err != nil {
			return nil, s.packageErr(err)
		}
		_ = s.Audit.Write(ctx, audit.Entry{Action: "package.create", TargetType: "package", TargetID: p.ID.String(),
			Metadata: map[string]any{"name": p.Name, "limits": in.Body.Limits}})
		return &oneOut{Body: toPackageBody(p, 0)}, nil
	})

	type updateIn struct {
		ID   uuid.UUID `path:"id"`
		Body packageInput
	}
	type updateOut struct {
		Body struct {
			Package packageBody `json:"package"`
			Job     *jobBody    `json:"job,omitempty" doc:"Applies the new disk space, memory or CPU to the accounts; missing when nothing changes on the server"`
		}
	}
	huma.Register(s.api, op("updatePackage", http.MethodPut, "/api/v1/packages/{id}", "Change a package and the limits of its accounts", tags, false),
		func(ctx context.Context, in *updateIn) (*updateOut, error) {
			user, err := s.packageAdmin(ctx, in.ID.String())
			if err != nil {
				return nil, err
			}
			name, err := packageName(in.Body.Name)
			if err != nil {
				return nil, err
			}
			var before, after sqlc.Package
			var accounts int64
			err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
				q := s.Q.WithTx(tx)
				var err error
				if err := q.LockUserChanges(ctx); err != nil {
					return err
				}
				if before, err = q.GetPackageForUpdate(ctx, sqlc.GetPackageForUpdateParams{ID: in.ID, Owner: packageOwner(user)}); err != nil {
					return err
				}
				if err := withinAllowance(ctx, q, user, func(rows []sqlc.ListResellerAccountLimitsRow) []limits.Limits {
					out := make([]limits.Limits, 0, len(rows))
					for _, r := range rows {
						if r.PackageID != nil && *r.PackageID == in.ID {
							out = append(out, in.Body.Limits)
						} else {
							out = append(out, limits.Parse(r.Limits))
						}
					}
					return out
				}); err != nil {
					return err
				}
				if after, err = q.UpdatePackage(ctx, sqlc.UpdatePackageParams{ID: in.ID, Name: name, Limits: in.Body.Limits.JSON()}); err != nil {
					return err
				}
				accounts, err = q.CopyPackageLimits(ctx, in.ID)
				return err
			})
			if err != nil {
				return nil, s.packageErr(err)
			}
			o := &updateOut{}
			o.Body.Package = toPackageBody(after, accounts)
			meta := map[string]any{"name": after.Name, "limits": in.Body.Limits, "limits_before": limits.Parse(before.Limits), "accounts": accounts}
			if accounts > 0 && !limits.Parse(before.Limits).SameResources(in.Body.Limits) {
				job, err := s.Jobs.EnqueuePackageLimits(ctx, user.UserID, in.ID)
				if err != nil {
					return nil, errInternal()
				}
				j := toJobBody(job)
				o.Body.Job, meta["job_id"] = &j, job.ID.String()
			}
			_ = s.Audit.Write(ctx, audit.Entry{Action: "package.update", TargetType: "package", TargetID: in.ID.String(), Metadata: meta})
			return o, nil
		})

	type idIn struct {
		ID uuid.UUID `path:"id"`
	}
	del := op("deletePackage", http.MethodDelete, "/api/v1/packages/{id}", "Delete a package no account has", tags, false)
	del.DefaultStatus = http.StatusNoContent
	huma.Register(s.api, del, func(ctx context.Context, in *idIn) (*struct{}, error) {
		user, err := s.packageAdmin(ctx, in.ID.String())
		if err != nil {
			return nil, err
		}
		var p sqlc.Package
		err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
			q := s.Q.WithTx(tx)
			var err error
			if p, err = q.GetPackageForUpdate(ctx, sqlc.GetPackageForUpdateParams{ID: in.ID, Owner: packageOwner(user)}); err != nil {
				return err
			}
			return q.DeletePackage(ctx, in.ID) // refused by the foreign key while an account has it
		})
		if err != nil {
			return nil, s.packageErr(err)
		}
		_ = s.Audit.Write(ctx, audit.Entry{Action: "package.delete", TargetType: "package", TargetID: in.ID.String(), Metadata: map[string]any{"name": p.Name}})
		return nil, nil
	})

	type assignIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			PackageID string `json:"package_id" maxLength:"36" doc:"Empty: no package, the server's own limits"`
		}
	}
	assign := op("setAccountPackage", http.MethodPut, "/api/v1/accounts/{id}/package", "Give a hosting account another package", []string{"accounts"}, false)
	assign.DefaultStatus = http.StatusAccepted
	huma.Register(s.api, assign, func(ctx context.Context, in *assignIn) (*accountChange, error) {
		a, owner, err := s.loadAccountFor(ctx, in.ID, authz.AccountPackage)
		if err != nil {
			return nil, err
		}
		p, err := s.active(ctx)
		if err != nil {
			return nil, err
		}
		if err := s.limit(ctx, ratelimit.UsersPerUser, p.UserID.String()); err != nil {
			return nil, err
		}
		var next sqlc.HostingAccount
		err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
			q := s.Q.WithTx(tx)
			if err := q.LockUserChanges(ctx); err != nil {
				return err
			}
			pkg, lim, err := packageFor(ctx, q, p, in.Body.PackageID)
			if err != nil {
				return err
			}
			theirs := hostingAdmin(p)
			if !theirs {
				now, err := q.GetHostingAccount(ctx, a.ID)
				if errors.Is(err, pgx.ErrNoRows) {
					return errNotFound()
				} else if err != nil {
					return err
				}
				if now.Held {
					return apiErr(http.StatusConflict, "account_held")
				}
			}
			if err := withinAllowance(ctx, q, p, func(rows []sqlc.ListResellerAccountLimitsRow) []limits.Limits {
				out := make([]limits.Limits, 0, len(rows))
				for _, r := range rows {
					if r.ID == a.ID {
						theirs = true
						r.Limits = lim
					}
					out = append(out, limits.Parse(r.Limits))
				}
				return out
			}); err != nil {
				return err
			}
			if !theirs { // its owner just left this reseller
				return errNotFound()
			}
			next, err = q.SetAccountPackage(ctx, sqlc.SetAccountPackageParams{ID: a.ID, PackageID: pkg, Limits: lim})
			if errors.Is(err, pgx.ErrNoRows) {
				return apiErr(http.StatusConflict, "account_busy") // being deleted
			}
			return err
		})
		if err != nil {
			return nil, s.packageErr(err)
		}
		job, err := s.Jobs.EnqueueAccountLimits(ctx, p.UserID, a.ID)
		if err != nil {
			return nil, errInternal()
		}
		_ = s.Audit.Write(ctx, audit.Entry{Action: "account.package", TargetType: "hosting_account", TargetID: a.ID.String(),
			Metadata: map[string]any{"name": a.Name, "package_id": next.PackageID, "package_id_before": a.PackageID, "job_id": job.ID.String()}})
		out := &accountChange{}
		out.Body.Account, out.Body.Job = toAccountBody(next, owner), toJobBody(job)
		return out, nil
	})

	type used struct {
		Used  int64 `json:"used"`
		Limit int64 `json:"limit" doc:"0: none allowed"`
	}
	type usageOut struct {
		Body struct {
			Package   string `json:"package" doc:"The package's name; empty without one"`
			Sites     used   `json:"sites"`
			Databases used   `json:"databases"`
			Mailboxes used   `json:"mailboxes"`
			Apps      used   `json:"apps"`
		}
	}
	huma.Register(s.api, op("getAccountUsage", http.MethodGet, "/api/v1/accounts/{id}/usage", "What a hosting account has and may have", []string{"accounts"}, false),
		func(ctx context.Context, in *idIn) (*usageOut, error) {
			a, _, err := s.loadAccountFor(ctx, in.ID, authz.AccountRead)
			if err != nil {
				return nil, err
			}
			u, err := s.Q.GetAccountUsage(ctx, a.ID)
			if err != nil {
				return nil, errInternal()
			}
			l := limits.Parse(a.Limits)
			o := &usageOut{}
			b := &o.Body
			b.Package = u.PackageName
			b.Sites = used{u.Sites, l.MaxSites()}
			b.Databases = used{u.Databases, l.MaxDatabases()}
			b.Mailboxes = used{u.Mailboxes, l.MaxMailboxes()}
			b.Apps = used{u.Apps, l.MaxApps()}
			return o, nil
		})
}
