package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

// Apps (PLAN §15, Phase 2a step 1): the apps themselves. Deploys,
// releases, domains and logs arrive in later steps.

// MaxAppsPerAccount is the default limit (P2-D11); limits.apps overrides it.
const MaxAppsPerAccount = 10

// appPreset fills in an app's commands; every field stays editable.
type appPreset struct {
	Key        string `json:"key" example:"node-npm"`
	Runtime    string `json:"runtime" enum:"node,python,ruby"`
	BuildCmd   string `json:"build_cmd"`
	ReleaseCmd string `json:"release_cmd"`
	StartCmd   string `json:"start_cmd"`
	HealthPath string `json:"health_path"`
}

// appPresets (P2-D7): Node.js with the package manager its lockfile names;
// Python with gunicorn (WSGI) or uvicorn (ASGI), and Django; Ruby with puma
// (Rack) and Rails. The app listens
// on $PORT (gunicorn reads it itself). Python commands run inside the
// release's own virtual environment, which the image makes.
var appPresets = []appPreset{
	{Key: "node-npm", Runtime: "node", BuildCmd: "npm ci && npm run build --if-present", StartCmd: "npm start", HealthPath: "/"},
	{Key: "node-pnpm", Runtime: "node", BuildCmd: "pnpm install --frozen-lockfile && pnpm run --if-present build", StartCmd: "pnpm start", HealthPath: "/"},
	{Key: "node-yarn", Runtime: "node", BuildCmd: "yarn install --immutable && yarn run build", StartCmd: "yarn start", HealthPath: "/"},
	{Key: "custom", Runtime: "node", StartCmd: "node server.js", HealthPath: "/"},
	{Key: "python-gunicorn", Runtime: "python", BuildCmd: "pip install -r requirements.txt", StartCmd: "gunicorn app:app", HealthPath: "/"},
	{Key: "python-uvicorn", Runtime: "python", BuildCmd: "pip install -r requirements.txt", StartCmd: `uvicorn main:app --host 0.0.0.0 --port "$PORT"`, HealthPath: "/"},
	{
		Key: "django", Runtime: "python",
		BuildCmd:   "pip install -r requirements.txt && python manage.py collectstatic --noinput",
		ReleaseCmd: "python manage.py migrate --noinput",
		// The project folder is the one holding wsgi.py.
		StartCmd:   `gunicorn "$(dirname */wsgi.py | head -n 1).wsgi"`,
		HealthPath: "/",
	},
	{Key: "custom", Runtime: "python", BuildCmd: "pip install -r requirements.txt", StartCmd: "python app.py", HealthPath: "/"},
	{Key: "ruby-rack", Runtime: "ruby", BuildCmd: "bundle install", StartCmd: `bundle exec puma -b "tcp://0.0.0.0:$PORT"`, HealthPath: "/"},
	{
		Key: "rails", Runtime: "ruby",
		BuildCmd:   "bundle install && bundle exec rails assets:precompile",
		ReleaseCmd: "bundle exec rails db:migrate",
		// Rails' own puma config reads $PORT; /up is Rails' health check.
		StartCmd:   "bundle exec puma -C config/puma.rb",
		HealthPath: "/up",
	},
	{Key: "custom", Runtime: "ruby", BuildCmd: "bundle install", StartCmd: "bundle exec ruby app.rb", HealthPath: "/"},
}

// appRuntimes are the runtimes in the order the panel offers them.
var appRuntimes = []string{"node", "python", "ruby"}

func presetKnown(runtime, key string) bool {
	return slices.ContainsFunc(appPresets, func(p appPreset) bool { return p.Key == key && p.Runtime == runtime })
}

type appBody struct {
	ID             uuid.UUID  `json:"id"`
	AccountID      uuid.UUID  `json:"account_id"`
	Name           string     `json:"name" example:"shop-api"`
	Runtime        string     `json:"runtime" enum:"node,python,ruby"`
	RuntimeVersion string     `json:"runtime_version" example:"24"`
	Preset         string     `json:"preset"`
	GitURL         string     `json:"git_url" example:"https://github.com/acme/shop-api.git"`
	GitBranch      string     `json:"git_branch" example:"main"`
	BuildCmd       string     `json:"build_cmd"`
	ReleaseCmd     string     `json:"release_cmd"`
	StartCmd       string     `json:"start_cmd"`
	HealthPath     string     `json:"health_path"`
	Status         string     `json:"status" enum:"new,deploying,running,failed,stopped" doc:"new: never deployed; failed: the last deploy failed (an earlier release may still serve)"`
	CurrentRelease *uuid.UUID `json:"current_release_id" doc:"The live release; null before the first successful deploy"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func toApp(a sqlc.App) appBody {
	return appBody{
		ID: a.ID, AccountID: a.AccountID, Name: a.Name, Runtime: a.Runtime, RuntimeVersion: a.RuntimeVersion, Preset: a.Preset,
		GitURL: a.GitUrl, GitBranch: a.GitBranch, BuildCmd: a.BuildCmd, ReleaseCmd: a.ReleaseCmd, StartCmd: a.StartCmd,
		HealthPath: a.HealthPath, Status: a.Status, CurrentRelease: a.CurrentReleaseID, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
}

// appInput is the editable part of an app, checked together.
type appInput struct {
	RuntimeVersion, Preset, GitURL, GitBranch, BuildCmd, ReleaseCmd, StartCmd, HealthPath string
}

func (in *appInput) check(runtime string) error {
	var err error
	bad := func(code string) error { return apiErr(http.StatusUnprocessableEntity, code) }
	if !presetKnown(runtime, in.Preset) {
		return bad("invalid_app_preset")
	}
	if in.GitURL, err = validate.GitURL(in.GitURL); err != nil {
		return bad("invalid_git_url")
	}
	if in.GitBranch, err = validate.GitBranch(in.GitBranch); err != nil {
		return bad("invalid_git_branch")
	}
	if in.BuildCmd, err = validate.AppCommand(in.BuildCmd, false); err != nil {
		return bad("invalid_app_command")
	}
	if in.ReleaseCmd, err = validate.AppCommand(in.ReleaseCmd, false); err != nil {
		return bad("invalid_app_command")
	}
	if in.StartCmd, err = validate.AppCommand(in.StartCmd, true); err != nil {
		return bad("invalid_app_command")
	}
	if in.HealthPath, err = validate.HealthPath(in.HealthPath); err != nil {
		return bad("invalid_health_path")
	}
	return nil
}

// runtimeVersions returns the versions each runtime's app image offers on
// this server; a runtime without an image has none.
func (s *Server) runtimeVersions(ctx context.Context) (map[string][]string, error) {
	si, err := s.Agent.SystemInfo(ctx)
	if err != nil {
		s.Log.Warn("agent.system_info", "err", err)
		return nil, apiErr(http.StatusBadGateway, "agent_unavailable")
	}
	return map[string][]string{"node": si.GetNodeVersions(), "python": si.GetPythonVersions(), "ruby": si.GetRubyVersions()}, nil
}

func (s *Server) checkRuntimeVersion(ctx context.Context, runtime, v string) error {
	all, err := s.runtimeVersions(ctx)
	if err != nil {
		return err
	}
	versions := all[runtime]
	if len(versions) == 0 {
		return apiErr(http.StatusConflict, "apps_unavailable")
	}
	if !slices.Contains(versions, v) {
		return apiErr(http.StatusUnprocessableEntity, "runtime_version_unavailable")
	}
	return nil
}

// appLimit is limits.apps of the account, or the default.
func appLimit(limits []byte) int64 {
	var l struct {
		Apps int64 `json:"apps"`
	}
	if len(limits) > 0 && json.Unmarshal(limits, &l) == nil && l.Apps > 0 {
		return l.Apps
	}
	return MaxAppsPerAccount
}

// appAccount loads the account for an app call, as cronAccount does.
func (s *Server) appAccount(ctx context.Context, id uuid.UUID, write bool) (sqlc.HostingAccount, error) {
	action := authz.AppRead
	if write {
		action = authz.AppWrite
	}
	return s.appAccountAs(ctx, id, action, ratelimit.AppPerUser)
}

// appAccountAs loads the account for action; anything but reading is
// refused while the account is suspended and counts against rule.
func (s *Server) appAccountAs(ctx context.Context, id uuid.UUID, action authz.Action, rule ratelimit.Rule) (sqlc.HostingAccount, error) {
	p, err := s.active(ctx)
	if err != nil {
		return sqlc.HostingAccount{}, err
	}
	write := action != authz.AppRead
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
		if err := s.limit(ctx, rule, p.UserID.String()); err != nil {
			return a, err
		}
	}
	return a, nil
}

// loadAppFor loads an app and checks access through its account. A user
// without access gets 404, as for every other resource.
func (s *Server) loadAppFor(ctx context.Context, id uuid.UUID, write bool) (sqlc.App, sqlc.HostingAccount, error) {
	action := authz.AppRead
	if write {
		action = authz.AppWrite
	}
	return s.loadAppAs(ctx, id, action, ratelimit.AppPerUser)
}

// loadAppAs loads an app for action (see appAccountAs).
func (s *Server) loadAppAs(ctx context.Context, id uuid.UUID, action authz.Action, rule ratelimit.Rule) (sqlc.App, sqlc.HostingAccount, error) {
	if _, err := s.active(ctx); err != nil {
		return sqlc.App{}, sqlc.HostingAccount{}, err
	}
	app, err := s.Q.GetApp(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return app, sqlc.HostingAccount{}, errNotFound()
	} else if err != nil {
		return app, sqlc.HostingAccount{}, err
	}
	a, err := s.appAccountAs(ctx, app.AccountID, action, rule)
	return app, a, err
}

// appChange runs fn holding the account's row lock, so the app count and
// name checks cannot race.
func (s *Server) appChange(ctx context.Context, a sqlc.HostingAccount, fn func(q *sqlc.Queries) error) error {
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := s.Q.WithTx(tx)
		if _, err := q.LockHostingAccount(ctx, a.ID); err != nil {
			return err
		}
		return fn(q)
	})
	var he huma.StatusError
	switch {
	case err == nil || errors.As(err, &he):
		return err
	case errors.Is(err, pgx.ErrNoRows):
		return errNotFound()
	case isUniqueViolation(err):
		return apiErr(http.StatusConflict, "app_name_taken")
	}
	s.Log.Error("app.change", "err", err)
	return err
}

// auditApp records an app change. Commands are recorded as a SHA-256
// prefix (they may hold tokens), the Git URL in full (it cannot hold
// credentials).
func (s *Server) auditApp(ctx context.Context, a sqlc.HostingAccount, action string, app sqlc.App, err error) {
	result := audit.Success
	meta := map[string]any{"account": a.Name, "app": app.Name}
	if app.StartCmd != "" {
		h := sha256.Sum256([]byte(app.BuildCmd + "\x00" + app.ReleaseCmd + "\x00" + app.StartCmd))
		meta["runtime"], meta["runtime_version"], meta["git_url"], meta["git_branch"] = app.Runtime, app.RuntimeVersion, app.GitUrl, app.GitBranch
		meta["commands_sha256"] = hex.EncodeToString(h[:8])
	}
	if err != nil {
		var he huma.StatusError
		if !errors.As(err, &he) {
			return
		}
		result = audit.Error
		meta["error"] = he.Error()
	}
	_ = s.Audit.Write(ctx, audit.Entry{Action: action, TargetType: "app", TargetID: app.ID.String(), Result: result, Metadata: meta})
}

func (s *Server) registerApps() {
	tags := []string{"apps"}

	type runtimeOut struct {
		Runtime  string   `json:"runtime" enum:"node,python,ruby"`
		Versions []string `json:"versions" doc:"Versions this server offers, newest last; empty when the runtime is off here"`
	}
	type presetsOut struct {
		Body struct {
			Presets      []appPreset  `json:"presets"`
			Runtimes     []runtimeOut `json:"runtimes"`
			NodeVersions []string     `json:"node_versions" doc:"Node.js major versions this server offers; empty when apps are off (also in runtimes)"`
		}
	}
	huma.Register(s.api, op("getAppPresets", http.MethodGet, "/api/v1/apps/presets", "Presets and runtime versions for new apps", tags, false),
		func(ctx context.Context, _ *struct{}) (*presetsOut, error) {
			if _, err := s.active(ctx); err != nil {
				return nil, err
			}
			all, err := s.runtimeVersions(ctx)
			if err != nil {
				return nil, err
			}
			o := &presetsOut{}
			o.Body.Presets = appPresets
			for _, rt := range appRuntimes {
				o.Body.Runtimes = append(o.Body.Runtimes, runtimeOut{Runtime: rt, Versions: append([]string{}, all[rt]...)})
			}
			o.Body.NodeVersions = append([]string{}, all["node"]...)
			return o, nil
		})

	type listIn struct {
		AccountID uuid.UUID `path:"id"`
	}
	type listOut struct {
		Body struct {
			Items []appBody `json:"items"`
			Limit int64     `json:"limit" doc:"How many apps this account may have"`
		}
	}
	huma.Register(s.api, op("listApps", http.MethodGet, "/api/v1/accounts/{id}/apps", "List a hosting account's apps", tags, false),
		func(ctx context.Context, in *listIn) (*listOut, error) {
			a, err := s.appAccount(ctx, in.AccountID, false)
			if err != nil {
				return nil, err
			}
			rows, err := s.Q.ListApps(ctx, a.ID)
			if err != nil {
				return nil, err
			}
			o := &listOut{}
			o.Body.Items, o.Body.Limit = make([]appBody, 0, len(rows)), appLimit(a.Limits)
			for _, r := range rows {
				o.Body.Items = append(o.Body.Items, toApp(r))
			}
			return o, nil
		})

	type appOut struct{ Body appBody }
	type AppFields struct {
		RuntimeVersion string `json:"runtime_version" minLength:"1" maxLength:"5" example:"24" doc:"A version of the app's runtime from /apps/presets"`
		Preset         string `json:"preset" minLength:"1" maxLength:"32" example:"node-npm"`
		GitURL         string `json:"git_url" minLength:"1" maxLength:"512" example:"https://github.com/acme/shop-api.git" doc:"https (public repositories) or SSH: ssh://git@host/path or git@host:path, cloned with the app's deploy key"`
		GitBranch      string `json:"git_branch" minLength:"1" maxLength:"100" example:"main"`
		BuildCmd       string `json:"build_cmd" maxLength:"4096" doc:"Run in a build container; empty to skip"`
		ReleaseCmd     string `json:"release_cmd" maxLength:"4096" doc:"Run before the new release starts (migrations); empty to skip"`
		StartCmd       string `json:"start_cmd" minLength:"1" maxLength:"4096" doc:"Starts the app; it must listen on $PORT"`
		HealthPath     string `json:"health_path" maxLength:"200" example:"/" doc:"Requested over HTTP before the app takes traffic; default /"`
	}
	type createIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			Name    string `json:"name" minLength:"2" maxLength:"32" example:"shop-api" doc:"a-z, 0-9 and -, starting with a letter"`
			Runtime string `json:"runtime" enum:"node,python,ruby" doc:"Cannot change later"`
			AppFields
		}
	}
	created := op("createApp", http.MethodPost, "/api/v1/accounts/{id}/apps", "Add an app to a hosting account (not deployed yet)", tags, false)
	created.DefaultStatus = http.StatusCreated
	huma.Register(s.api, created, func(ctx context.Context, in *createIn) (*appOut, error) {
		name, err := validate.AppName(in.Body.Name)
		if err != nil {
			return nil, apiErr(http.StatusUnprocessableEntity, "invalid_app_name")
		}
		f := appInput(in.Body.AppFields)
		if err := f.check(in.Body.Runtime); err != nil {
			return nil, err
		}
		a, err := s.appAccount(ctx, in.AccountID, true)
		if err != nil {
			return nil, err
		}
		if err := s.checkRuntimeVersion(ctx, in.Body.Runtime, f.RuntimeVersion); err != nil {
			return nil, err
		}
		var row sqlc.App
		err = s.appChange(ctx, a, func(q *sqlc.Queries) error {
			n, err := q.CountApps(ctx, a.ID)
			if err != nil {
				return err
			}
			if n >= appLimit(a.Limits) {
				return apiErr(http.StatusConflict, "app_limit_reached")
			}
			row, err = q.CreateApp(ctx, sqlc.CreateAppParams{
				AccountID: a.ID, Name: name, Runtime: in.Body.Runtime, RuntimeVersion: f.RuntimeVersion, Preset: f.Preset,
				GitUrl: f.GitURL, GitBranch: f.GitBranch, BuildCmd: f.BuildCmd, ReleaseCmd: f.ReleaseCmd,
				StartCmd: f.StartCmd, HealthPath: f.HealthPath,
			})
			return err
		})
		if row.ID == uuid.Nil {
			row.Name = name
		}
		s.auditApp(ctx, a, "app.create", row, err)
		if err != nil {
			return nil, err
		}
		return &appOut{Body: toApp(row)}, nil
	})

	type idIn struct {
		ID uuid.UUID `path:"id"`
	}
	huma.Register(s.api, op("getApp", http.MethodGet, "/api/v1/apps/{id}", "An app", tags, false),
		func(ctx context.Context, in *idIn) (*appOut, error) {
			app, _, err := s.loadAppFor(ctx, in.ID, false)
			if err != nil {
				return nil, err
			}
			return &appOut{Body: toApp(app)}, nil
		})

	type updateIn struct {
		ID   uuid.UUID `path:"id"`
		Body AppFields
	}
	huma.Register(s.api, op("updateApp", http.MethodPut, "/api/v1/apps/{id}", "Change an app's settings (takes effect on the next deploy)", tags, false),
		func(ctx context.Context, in *updateIn) (*appOut, error) {
			f := appInput(in.Body)
			app, a, err := s.loadAppFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			if err := f.check(app.Runtime); err != nil {
				return nil, err
			}
			if f.RuntimeVersion != app.RuntimeVersion {
				if err := s.checkRuntimeVersion(ctx, app.Runtime, f.RuntimeVersion); err != nil {
					return nil, err
				}
			}
			row := app
			err = s.appChange(ctx, a, func(q *sqlc.Queries) error {
				var err error
				row, err = q.UpdateApp(ctx, sqlc.UpdateAppParams{
					ID: app.ID, RuntimeVersion: f.RuntimeVersion, Preset: f.Preset, GitUrl: f.GitURL, GitBranch: f.GitBranch,
					BuildCmd: f.BuildCmd, ReleaseCmd: f.ReleaseCmd, StartCmd: f.StartCmd, HealthPath: f.HealthPath,
				})
				return err
			})
			s.auditApp(ctx, a, "app.update", row, err)
			if err != nil {
				return nil, err
			}
			return &appOut{Body: toApp(row)}, nil
		})

	del := op("deleteApp", http.MethodDelete, "/api/v1/apps/{id}", "Delete an app", tags, false)
	del.DefaultStatus = http.StatusNoContent
	huma.Register(s.api, del, func(ctx context.Context, in *idIn) (*struct{}, error) {
		app, a, err := s.loadAppFor(ctx, in.ID, true)
		if err != nil {
			return nil, err
		}
		if app.Status == jobs.AppDeploying {
			return nil, apiErr(http.StatusConflict, "app_busy")
		}
		err = s.appChange(ctx, a, func(q *sqlc.Queries) error { return q.DeleteApp(ctx, app.ID) })
		s.auditApp(ctx, a, "app.delete", app, err)
		if err != nil {
			return nil, err
		}
		// The containers and the folder go in the background; the edge
		// drops the app's domains first.
		p, _ := s.active(ctx)
		if _, err := s.Jobs.EnqueueAppRemove(ctx, p.UserID, a.ID, app.ID, app.Name); err != nil {
			s.Log.Error("app.remove.enqueue", "err", err)
		}
		return nil, nil
	})

	s.registerAppDeploys()
	s.registerAppEnv()
}
