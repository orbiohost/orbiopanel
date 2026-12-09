package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
)

// Limits on what one account may hold; an account's limits.databases can
// lower the first.
const (
	maxDatabasesPerAccount = 100
	maxDbUsersPerAccount   = 100
)

// dbShortName is the part after "<account>_"; the agent checks the same rule.
var dbShortName = regexp.MustCompile(`^[a-z0-9][a-z0-9_]{0,31}$`)

var dbErrorStatus = map[string]int{
	"invalid_db_name": http.StatusUnprocessableEntity, "invalid_db_access": http.StatusUnprocessableEntity,
	"db_exists": http.StatusConflict, "db_user_exists": http.StatusConflict, "account_missing": http.StatusConflict,
	"db_not_found": http.StatusNotFound, "db_user_not_found": http.StatusNotFound,
	"databases_unavailable": http.StatusServiceUnavailable,
}

// dbFailure turns an agent error into a status and a stable code.
func (s *Server) dbFailure(err error) (int, string) {
	code := agentclient.ErrorCode(err)
	if st, ok := dbErrorStatus[code]; ok {
		return st, code
	}
	if code != "agent_unavailable" {
		s.Log.Warn("agent.databases", "err", err)
		code = "agent_error"
	}
	return http.StatusBadGateway, code
}

func (s *Server) dbErr(err error) error { return apiErr(s.dbFailure(err)) }

type dbGrantBody struct {
	UserID   uuid.UUID `json:"user_id"`
	UserName string    `json:"user_name" example:"shop_app"`
	Access   string    `json:"access" enum:"all,read_only"`
}

type databaseBody struct {
	ID            uuid.UUID     `json:"id"`
	AccountID     uuid.UUID     `json:"account_id"`
	Name          string        `json:"name" example:"shop_wp" doc:"Full name, as used to connect"`
	SizeBytes     int64         `json:"size_bytes" doc:"Data and indexes, as last measured"`
	SizeCheckedAt *time.Time    `json:"size_checked_at,omitempty"`
	Grants        []dbGrantBody `json:"grants"`
	CreatedAt     time.Time     `json:"created_at"`
}

type dbUserGrantBody struct {
	DatabaseID   uuid.UUID `json:"database_id"`
	DatabaseName string    `json:"database_name" example:"shop_wp"`
	Access       string    `json:"access" enum:"all,read_only"`
}

type dbUserBody struct {
	ID        uuid.UUID         `json:"id"`
	AccountID uuid.UUID         `json:"account_id"`
	Name      string            `json:"name" example:"shop_app" doc:"Full name, as used to connect"`
	Grants    []dbUserGrantBody `json:"grants"`
	CreatedAt time.Time         `json:"created_at"`
}

// dbPasswordOut carries a new password. It is shown once and never stored.
type dbPasswordOut struct {
	Body struct {
		User     dbUserBody `json:"user"`
		Password string     `json:"password" doc:"Shown once; the panel does not keep it"`
	}
}

func accessOf(name string) (agentclient.DbAccess, bool) {
	switch name {
	case "all":
		return agentclient.DbAccessAll, true
	case "read_only":
		return agentclient.DbAccessReadOnly, true
	}
	return agentclient.DbAccessNone, false
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// dbAccount loads the account for a database call: DbRead or DbWrite, no
// access while it is being deleted, read-only while suspended, and the
// per-user rate limit on changes.
func (s *Server) dbAccount(ctx context.Context, id uuid.UUID, write bool) (sqlc.HostingAccount, error) {
	p, err := s.active(ctx)
	if err != nil {
		return sqlc.HostingAccount{}, err
	}
	action := authz.DbRead
	if write {
		action = authz.DbWrite
	}
	a, _, err := s.loadAccountFor(ctx, id, action)
	if err != nil {
		return a, err
	}
	if a.Status == jobs.AccountDeleting || a.DesiredStatus == jobs.DesireDeleted {
		return a, apiErr(http.StatusConflict, "account_deleting")
	}
	if write {
		if a.Status == jobs.AccountSuspended || a.DesiredStatus == jobs.DesireSuspended {
			return a, apiErr(http.StatusConflict, "account_suspended")
		}
		if err := s.limit(ctx, ratelimit.DatabasesPerUser, p.UserID.String()); err != nil {
			return a, err
		}
	}
	return a, nil
}

// loadDatabaseFor fetches a database and its account; callers who may not
// read the account get 404.
func (s *Server) loadDatabaseFor(ctx context.Context, id uuid.UUID, write bool) (sqlc.CustomerDatabase, sqlc.HostingAccount, error) {
	if _, err := s.active(ctx); err != nil {
		return sqlc.CustomerDatabase{}, sqlc.HostingAccount{}, err
	}
	d, err := s.Q.GetCustomerDatabase(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, sqlc.HostingAccount{}, errNotFound()
	} else if err != nil {
		return d, sqlc.HostingAccount{}, errInternal()
	}
	a, err := s.dbAccount(ctx, d.AccountID, write)
	return d, a, err
}

func (s *Server) loadDbUserFor(ctx context.Context, id uuid.UUID, write bool) (sqlc.CustomerDbUser, sqlc.HostingAccount, error) {
	if _, err := s.active(ctx); err != nil {
		return sqlc.CustomerDbUser{}, sqlc.HostingAccount{}, err
	}
	u, err := s.Q.GetCustomerDbUser(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, sqlc.HostingAccount{}, errNotFound()
	} else if err != nil {
		return u, sqlc.HostingAccount{}, errInternal()
	}
	a, err := s.dbAccount(ctx, u.AccountID, write)
	return u, a, err
}

// short strips "<account>_" from a stored full name.
func short(a sqlc.HostingAccount, full string) string { return strings.TrimPrefix(full, a.Name+"_") }

// dbChange runs fn in a transaction that holds the account's row lock, so
// changes to one account's databases (limits, grants) happen one at a time.
// fn calls the agent last; if the agent refuses, nothing is stored.
func (s *Server) dbChange(ctx context.Context, a sqlc.HostingAccount, fn func(q *sqlc.Queries) error) error {
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := s.Q.WithTx(tx)
		if _, err := q.LockHostingAccount(ctx, a.ID); err != nil {
			return err
		}
		return fn(q)
	})
	var he huma.StatusError
	if err == nil || errors.As(err, &he) {
		return err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound()
	}
	s.Log.Error("databases.change", "err", err)
	return errInternal()
}

func (s *Server) auditDB(ctx context.Context, a sqlc.HostingAccount, action, targetType string, target uuid.UUID, err error, meta map[string]any) {
	result := audit.Success
	if err != nil {
		var he huma.StatusError
		if !errors.As(err, &he) {
			return
		}
		result = audit.Error
		meta["error"] = he.Error()
	}
	meta["account"] = a.Name
	_ = s.Audit.Write(ctx, audit.Entry{Action: action, TargetType: targetType, TargetID: target.String(), Result: result, Metadata: meta})
}

// accountDatabases lists an account's databases and users with their grants.
func (s *Server) accountDatabases(ctx context.Context, a sqlc.HostingAccount) ([]databaseBody, []dbUserBody, error) {
	dbs, err := s.Q.ListCustomerDatabases(ctx, a.ID)
	if err != nil {
		return nil, nil, errInternal()
	}
	users, err := s.Q.ListCustomerDbUsers(ctx, a.ID)
	if err != nil {
		return nil, nil, errInternal()
	}
	grants, err := s.Q.ListCustomerDbGrants(ctx, a.ID)
	if err != nil {
		return nil, nil, errInternal()
	}
	byDB := map[uuid.UUID][]dbGrantBody{}
	byUser := map[uuid.UUID][]dbUserGrantBody{}
	for _, g := range grants {
		byDB[g.DbID] = append(byDB[g.DbID], dbGrantBody{UserID: g.DbUserID, UserName: g.UserName, Access: g.Privileges})
		byUser[g.DbUserID] = append(byUser[g.DbUserID], dbUserGrantBody{DatabaseID: g.DbID, DatabaseName: g.DbName, Access: g.Privileges})
	}
	outDBs := make([]databaseBody, 0, len(dbs))
	for _, d := range dbs {
		b := databaseBody{
			ID: d.ID, AccountID: d.AccountID, Name: d.Name, SizeBytes: d.SizeBytes, SizeCheckedAt: d.SizeCheckedAt,
			Grants: byDB[d.ID], CreatedAt: d.CreatedAt,
		}
		if b.Grants == nil {
			b.Grants = []dbGrantBody{}
		}
		outDBs = append(outDBs, b)
	}
	outUsers := make([]dbUserBody, 0, len(users))
	for _, u := range users {
		b := dbUserBody{ID: u.ID, AccountID: u.AccountID, Name: u.Name, Grants: byUser[u.ID], CreatedAt: u.CreatedAt}
		if b.Grants == nil {
			b.Grants = []dbUserGrantBody{}
		}
		outUsers = append(outUsers, b)
	}
	return outDBs, outUsers, nil
}

// refreshSizes stores the sizes the agent reports now. Failures are only
// logged: the list then shows the last sizes measured.
func (s *Server) refreshSizes(ctx context.Context, a sqlc.HostingAccount) {
	res, err := s.Agent.ListDatabases(ctx, agentAccount(a))
	if err != nil {
		s.Log.Warn("agent.databases.sizes", "account", a.Name, "code", agentclient.ErrorCode(err))
		return
	}
	dbs, err := s.Q.ListCustomerDatabases(ctx, a.ID)
	if err != nil {
		return
	}
	sizes := map[string]uint64{}
	for _, d := range res.GetDatabases() {
		sizes[d.GetName()] = d.GetSizeBytes()
	}
	for _, d := range dbs {
		if size, ok := sizes[short(a, d.Name)]; ok {
			_ = s.Q.SetCustomerDatabaseSize(ctx, sqlc.SetCustomerDatabaseSizeParams{ID: d.ID, SizeBytes: int64(min(size, 1<<62))}) //nolint:gosec // capped
		}
	}
}

func (s *Server) databaseBodyByID(ctx context.Context, a sqlc.HostingAccount, id uuid.UUID) (databaseBody, error) {
	dbs, _, err := s.accountDatabases(ctx, a)
	if err != nil {
		return databaseBody{}, err
	}
	for _, d := range dbs {
		if d.ID == id {
			return d, nil
		}
	}
	return databaseBody{}, errNotFound()
}

func (s *Server) dbUserBodyByID(ctx context.Context, a sqlc.HostingAccount, id uuid.UUID) (dbUserBody, error) {
	_, users, err := s.accountDatabases(ctx, a)
	if err != nil {
		return dbUserBody{}, err
	}
	for _, u := range users {
		if u.ID == id {
			return u, nil
		}
	}
	return dbUserBody{}, errNotFound()
}

func (s *Server) registerDatabases() {
	tags := []string{"databases"}
	created := func(id, method, path, summary string) huma.Operation {
		o := op(id, method, path, summary, tags, false)
		o.DefaultStatus = http.StatusCreated
		return o
	}
	noContent := func(id, method, path, summary string) huma.Operation {
		o := op(id, method, path, summary, tags, false)
		o.DefaultStatus = http.StatusNoContent
		return o
	}
	type accountIn struct {
		AccountID uuid.UUID `path:"id"`
	}
	type idIn struct {
		ID uuid.UUID `path:"id"`
	}

	type listDBOut struct {
		Body struct {
			Items []databaseBody `json:"items"`
			Limit int            `json:"limit" doc:"How many databases this account may have"`
		}
	}
	huma.Register(s.api, op("listDatabases", http.MethodGet, "/api/v1/accounts/{id}/databases", "List a hosting account's databases, with current sizes", tags, false),
		func(ctx context.Context, in *accountIn) (*listDBOut, error) {
			a, err := s.dbAccount(ctx, in.AccountID, false)
			if err != nil {
				return nil, err
			}
			s.refreshSizes(ctx, a)
			dbs, _, err := s.accountDatabases(ctx, a)
			if err != nil {
				return nil, err
			}
			o := &listDBOut{}
			o.Body.Items, o.Body.Limit = dbs, databaseLimit(a)
			return o, nil
		})

	type nameIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			Name string `json:"name" minLength:"1" maxLength:"32" pattern:"^[a-z0-9][a-z0-9_]*$" example:"wp" doc:"Lower-case letters, digits and _; the account name and _ are put in front"`
		}
	}
	type dbOut struct{ Body databaseBody }
	huma.Register(s.api, created("createDatabase", http.MethodPost, "/api/v1/accounts/{id}/databases", "Create a database in a hosting account"),
		func(ctx context.Context, in *nameIn) (*dbOut, error) {
			if !dbShortName.MatchString(in.Body.Name) {
				return nil, apiErr(http.StatusUnprocessableEntity, "invalid_db_name")
			}
			a, err := s.dbAccount(ctx, in.AccountID, true)
			if err != nil {
				return nil, err
			}
			var row sqlc.CustomerDatabase
			err = s.dbChange(ctx, a, func(q *sqlc.Queries) error {
				n, err := q.CountCustomerDatabases(ctx, a.ID)
				if err != nil {
					return err
				}
				if int(n) >= databaseLimit(a) {
					return apiErr(http.StatusConflict, "db_limit_reached")
				}
				if row, err = q.CreateCustomerDatabase(ctx, sqlc.CreateCustomerDatabaseParams{AccountID: a.ID, Name: a.Name + "_" + in.Body.Name}); err != nil {
					if isUniqueViolation(err) {
						return apiErr(http.StatusConflict, "db_exists")
					}
					return err
				}
				if _, err := s.Agent.CreateDatabase(ctx, agentAccount(a), in.Body.Name); err != nil {
					return s.dbErr(err)
				}
				return nil
			})
			s.auditDB(ctx, a, "db.create", "customer_database", row.ID, err, map[string]any{"name": a.Name + "_" + in.Body.Name})
			if err != nil {
				return nil, err
			}
			b, err := s.databaseBodyByID(ctx, a, row.ID)
			if err != nil {
				return nil, err
			}
			return &dbOut{Body: b}, nil
		})

	huma.Register(s.api, noContent("deleteDatabase", http.MethodDelete, "/api/v1/databases/{id}", "Drop a database and everything in it"),
		func(ctx context.Context, in *idIn) (*struct{}, error) {
			d, a, err := s.loadDatabaseFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			err = s.dbChange(ctx, a, func(q *sqlc.Queries) error {
				if err := q.DeleteCustomerDatabase(ctx, d.ID); err != nil {
					return err
				}
				// Already gone from the server is fine: the row goes too.
				if err := s.Agent.DropDatabase(ctx, agentAccount(a), short(a, d.Name)); err != nil && agentclient.ErrorCode(err) != "db_not_found" {
					return s.dbErr(err)
				}
				return nil
			})
			s.auditDB(ctx, a, "db.drop", "customer_database", d.ID, err, map[string]any{"name": d.Name})
			return nil, err
		})

	type grantsIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Grants []struct {
				UserID uuid.UUID `json:"user_id"`
				Access string    `json:"access" enum:"all,read_only"`
			} `json:"grants" maxItems:"100" doc:"Every user that should have access; users left out get none"`
		}
	}
	huma.Register(s.api, op("setDatabaseGrants", http.MethodPut, "/api/v1/databases/{id}/grants", "Set which database users may use a database", tags, false),
		func(ctx context.Context, in *grantsIn) (*dbOut, error) {
			d, a, err := s.loadDatabaseFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			want := map[uuid.UUID]string{}
			for _, g := range in.Body.Grants {
				if _, ok := accessOf(g.Access); !ok {
					return nil, apiErr(http.StatusUnprocessableEntity, "invalid_db_access")
				}
				if _, dup := want[g.UserID]; dup {
					return nil, apiErr(http.StatusUnprocessableEntity, "duplicate_db_user")
				}
				want[g.UserID] = g.Access
			}
			changes := map[string]any{}
			err = s.dbChange(ctx, a, func(q *sqlc.Queries) error {
				users, err := q.ListCustomerDbUsers(ctx, a.ID)
				if err != nil {
					return err
				}
				names := map[uuid.UUID]string{}
				for _, u := range users {
					names[u.ID] = u.Name
				}
				for id := range want {
					if _, ok := names[id]; !ok {
						return apiErr(http.StatusUnprocessableEntity, "db_user_not_found")
					}
				}
				grants, err := q.ListCustomerDbGrants(ctx, a.ID)
				if err != nil {
					return err
				}
				have := map[uuid.UUID]string{}
				for _, g := range grants {
					if g.DbID == d.ID {
						have[g.DbUserID] = g.Privileges
					}
				}
				// Apply each change on the server; if one fails, put back the
				// ones already made, so the server matches the rolled-back rows.
				type step struct {
					user     uuid.UUID
					from, to string // "" is no access
				}
				var steps []step
				for _, u := range users {
					if have[u.ID] != want[u.ID] {
						steps = append(steps, step{u.ID, have[u.ID], want[u.ID]})
					}
				}
				set := func(user uuid.UUID, access string) error {
					acc := agentclient.DbAccessNone
					if access != "" {
						acc, _ = accessOf(access)
					}
					return s.Agent.SetDbAccess(ctx, agentAccount(a), short(a, names[user]), short(a, d.Name), acc)
				}
				for i, st := range steps {
					if st.to == "" {
						err = q.DeleteCustomerDbGrant(ctx, sqlc.DeleteCustomerDbGrantParams{DbID: d.ID, DbUserID: st.user})
					} else {
						err = q.UpsertCustomerDbGrant(ctx, sqlc.UpsertCustomerDbGrantParams{DbID: d.ID, DbUserID: st.user, Privileges: st.to})
					}
					if err != nil {
						return err
					}
					if err := set(st.user, st.to); err != nil {
						for _, done := range steps[:i] {
							if rerr := set(done.user, done.from); rerr != nil {
								s.Log.Error("databases.grants.revert", "account", a.Name, "code", agentclient.ErrorCode(rerr))
							}
						}
						return s.dbErr(err)
					}
					to := st.to
					if to == "" {
						to = "none"
					}
					changes[names[st.user]] = to
				}
				return nil
			})
			s.auditDB(ctx, a, "db.grants.set", "customer_database", d.ID, err, map[string]any{"name": d.Name, "changes": changes})
			if err != nil {
				return nil, err
			}
			b, err := s.databaseBodyByID(ctx, a, d.ID)
			if err != nil {
				return nil, err
			}
			return &dbOut{Body: b}, nil
		})

	type listUsersOut struct {
		Body struct {
			Items []dbUserBody `json:"items"`
		}
	}
	type dbJobOut struct {
		Body struct {
			Job  jobBody `json:"job"`
			Path string  `json:"path" doc:"The dump file, relative to the account home"`
		}
	}
	accepted := func(id, method, path, summary string) huma.Operation {
		o := op(id, method, path, summary, tags, false)
		o.DefaultStatus = http.StatusAccepted
		return o
	}
	startDbJob := func(ctx context.Context, d sqlc.CustomerDatabase, a sqlc.HostingAccount, export bool, path string) (*dbJobOut, error) {
		p, err := s.active(ctx)
		if err != nil {
			return nil, err
		}
		enqueue, action := s.Jobs.EnqueueDbImport, "db.import"
		if export {
			enqueue, action = s.Jobs.EnqueueDbExport, "db.export"
		}
		job, err := enqueue(ctx, p.UserID, a.ID, d.ID, path)
		if err != nil {
			return nil, errInternal()
		}
		s.auditDB(ctx, a, action, "customer_database", d.ID, nil, map[string]any{"name": d.Name, "path": path, "job_id": job.ID.String()})
		o := &dbJobOut{}
		o.Body.Job, o.Body.Path = toJobBody(job), path
		return o, nil
	}
	huma.Register(s.api, accepted("exportDatabase", http.MethodPost, "/api/v1/databases/{id}/export", "Dump a database to a new .sql.gz file in the account home"),
		func(ctx context.Context, in *idIn) (*dbJobOut, error) {
			d, a, err := s.loadDatabaseFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			return startDbJob(ctx, d, a, true, exportPath(d.Name, time.Now()))
		})
	type importIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Path string `json:"path" minLength:"1" maxLength:"4096" example:"backups/site.sql.gz" doc:"A .sql or .sql.gz file in the account home (upload it with the file manager)"`
		}
	}
	huma.Register(s.api, accepted("importDatabase", http.MethodPost, "/api/v1/databases/{id}/import", "Run a .sql or .sql.gz file from the account home against a database"),
		func(ctx context.Context, in *importIn) (*dbJobOut, error) {
			path, err := dumpPathOf(in.Body.Path)
			if err != nil {
				return nil, err
			}
			d, a, err := s.loadDatabaseFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			return startDbJob(ctx, d, a, false, path)
		})

	huma.Register(s.api, op("listDbUsers", http.MethodGet, "/api/v1/accounts/{id}/db-users", "List a hosting account's database users", tags, false),
		func(ctx context.Context, in *accountIn) (*listUsersOut, error) {
			a, err := s.dbAccount(ctx, in.AccountID, false)
			if err != nil {
				return nil, err
			}
			_, users, err := s.accountDatabases(ctx, a)
			if err != nil {
				return nil, err
			}
			o := &listUsersOut{}
			o.Body.Items = users
			return o, nil
		})

	huma.Register(s.api, created("createDbUser", http.MethodPost, "/api/v1/accounts/{id}/db-users", "Create a database user; the password is shown once"),
		func(ctx context.Context, in *nameIn) (*dbPasswordOut, error) {
			if !dbShortName.MatchString(in.Body.Name) {
				return nil, apiErr(http.StatusUnprocessableEntity, "invalid_db_name")
			}
			a, err := s.dbAccount(ctx, in.AccountID, true)
			if err != nil {
				return nil, err
			}
			var row sqlc.CustomerDbUser
			var password string
			err = s.dbChange(ctx, a, func(q *sqlc.Queries) error {
				n, err := q.CountCustomerDbUsers(ctx, a.ID)
				if err != nil {
					return err
				}
				if int(n) >= maxDbUsersPerAccount {
					return apiErr(http.StatusConflict, "db_user_limit_reached")
				}
				if row, err = q.CreateCustomerDbUser(ctx, sqlc.CreateCustomerDbUserParams{AccountID: a.ID, Name: a.Name + "_" + in.Body.Name}); err != nil {
					if isUniqueViolation(err) {
						return apiErr(http.StatusConflict, "db_user_exists")
					}
					return err
				}
				if _, password, err = s.Agent.CreateDbUser(ctx, agentAccount(a), in.Body.Name); err != nil {
					return s.dbErr(err)
				}
				return nil
			})
			s.auditDB(ctx, a, "db.user.create", "customer_db_user", row.ID, err, map[string]any{"name": a.Name + "_" + in.Body.Name})
			if err != nil {
				return nil, err
			}
			b, err := s.dbUserBodyByID(ctx, a, row.ID)
			if err != nil {
				return nil, err
			}
			o := &dbPasswordOut{}
			o.Body.User, o.Body.Password = b, password
			return o, nil
		})

	huma.Register(s.api, op("resetDbUserPassword", http.MethodPost, "/api/v1/db-users/{id}/password", "Give a database user a new random password, shown once", tags, false),
		func(ctx context.Context, in *idIn) (*dbPasswordOut, error) {
			u, a, err := s.loadDbUserFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			password, aerr := s.Agent.ResetDbUserPassword(ctx, agentAccount(a), short(a, u.Name))
			if aerr != nil {
				err = s.dbErr(aerr)
			}
			s.auditDB(ctx, a, "db.user.password_reset", "customer_db_user", u.ID, err, map[string]any{"name": u.Name})
			if err != nil {
				return nil, err
			}
			b, err := s.dbUserBodyByID(ctx, a, u.ID)
			if err != nil {
				return nil, err
			}
			o := &dbPasswordOut{}
			o.Body.User, o.Body.Password = b, password
			return o, nil
		})

	huma.Register(s.api, noContent("deleteDbUser", http.MethodDelete, "/api/v1/db-users/{id}", "Drop a database user"),
		func(ctx context.Context, in *idIn) (*struct{}, error) {
			u, a, err := s.loadDbUserFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			err = s.dbChange(ctx, a, func(q *sqlc.Queries) error {
				if err := q.DeleteCustomerDbUser(ctx, u.ID); err != nil {
					return err
				}
				if err := s.Agent.DropDbUser(ctx, agentAccount(a), short(a, u.Name)); err != nil && agentclient.ErrorCode(err) != "db_user_not_found" {
					return s.dbErr(err)
				}
				return nil
			})
			s.auditDB(ctx, a, "db.user.drop", "customer_db_user", u.ID, err, map[string]any{"name": u.Name})
			return nil, err
		})
}

// dumpPathOf checks a dump path in the account home: .sql or .sql.gz. The
// agent checks it again, as the account's user.
func dumpPathOf(raw string) (string, error) {
	p, err := filePath(strings.TrimSpace(raw))
	if err != nil || p == "" || slices.Contains(strings.Split(p, "/"), "..") ||
		(!strings.HasSuffix(p, ".sql") && !strings.HasSuffix(p, ".sql.gz")) {
		return "", apiErr(http.StatusUnprocessableEntity, "invalid_dump_path")
	}
	return p, nil
}

// exportPath is where an export of database lands: a new, dated file.
func exportPath(full string, now time.Time) string {
	return "backups/databases/" + full + "-" + now.UTC().Format("20060102-150405") + ".sql.gz"
}

// databaseLimit is the account's limits.databases, capped at the server's.
func databaseLimit(a sqlc.HostingAccount) int {
	var lim struct {
		Databases int `json:"databases"`
	}
	if json.Unmarshal(a.Limits, &lim) == nil && lim.Databases > 0 {
		return min(lim.Databases, maxDatabasesPerAccount)
	}
	return maxDatabasesPerAccount
}
