package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

// An app's environment variables (PLAN P2-D8, Phase 2a step 3): sealed
// with the keyring, never returned after saving (only names), passed to
// builds and the app's containers. Saving restarts a running app with the
// same zero-downtime switch as a deploy.

const maxEnvVars = 100

type envVarBody struct {
	Name      string    `json:"name"`
	UpdatedAt time.Time `json:"updated_at"`
}

type envOut struct {
	Body struct {
		Items []envVarBody `json:"items" doc:"Names only; values are never returned"`
		Job   *jobBody     `json:"job,omitempty" doc:"The restart that applies the change, if the app was running and not deploying"`
	}
}

func (s *Server) listEnv(ctx context.Context, appID uuid.UUID) ([]envVarBody, error) {
	rows, err := s.Q.ListAppEnv(ctx, appID)
	if err != nil {
		return nil, errInternal()
	}
	out := make([]envVarBody, 0, len(rows))
	for _, r := range rows {
		out = append(out, envVarBody{Name: r.Name, UpdatedAt: r.UpdatedAt})
	}
	return out, nil
}

func (s *Server) registerAppEnv() {
	tags := []string{"apps"}

	type idIn struct {
		ID uuid.UUID `path:"id"`
	}
	huma.Register(s.api, op("listAppEnv", http.MethodGet, "/api/v1/apps/{id}/env", "The names of an app's environment variables", tags, false),
		func(ctx context.Context, in *idIn) (*envOut, error) {
			app, _, err := s.loadAppFor(ctx, in.ID, false)
			if err != nil {
				return nil, err
			}
			out := &envOut{}
			out.Body.Items, err = s.listEnv(ctx, app.ID)
			return out, err
		})

	type varIn struct {
		Name  string  `json:"name" minLength:"1" maxLength:"128"`
		Value *string `json:"value,omitempty" maxLength:"8192" doc:"Leave out to keep the saved value"`
	}
	type putIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Vars []varIn `json:"vars" maxItems:"100" doc:"The whole set: names left out are removed"`
		}
	}
	huma.Register(s.api, op("setAppEnv", http.MethodPut, "/api/v1/apps/{id}/env", "Replace an app's environment variables", tags, false),
		func(ctx context.Context, in *putIn) (*envOut, error) {
			seen := map[string]bool{}
			for _, v := range in.Body.Vars {
				if _, err := validate.EnvName(v.Name); err != nil || seen[v.Name] {
					return nil, apiErr(http.StatusUnprocessableEntity, "invalid_env")
				}
				seen[v.Name] = true
				if v.Value != nil && validate.EnvValue(*v.Value) != nil {
					return nil, apiErr(http.StatusUnprocessableEntity, "invalid_env")
				}
			}
			if len(in.Body.Vars) > maxEnvVars {
				return nil, apiErr(http.StatusUnprocessableEntity, "invalid_env")
			}
			app, a, err := s.loadAppFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			if s.Keys == nil {
				return nil, errInternal()
			}
			var set, removed []string
			err = s.appChange(ctx, a, func(q *sqlc.Queries) error {
				stored, err := q.ListAppEnv(ctx, app.ID)
				if err != nil {
					return err
				}
				have := make(map[string]bool, len(stored))
				for _, r := range stored {
					have[r.Name] = true
				}
				keep := make([]string, 0, len(in.Body.Vars))
				for _, v := range in.Body.Vars {
					keep = append(keep, v.Name)
					if v.Value == nil {
						if !have[v.Name] {
							return apiErr(http.StatusUnprocessableEntity, "env_value_required")
						}
						continue
					}
					sealed, err := s.Keys.Seal([]byte(*v.Value), jobs.AppEnvAAD(app.ID, v.Name))
					if err != nil {
						return err
					}
					if err := q.UpsertAppEnv(ctx, sqlc.UpsertAppEnvParams{AppID: app.ID, Name: v.Name, ValueSealed: sealed}); err != nil {
						return err
					}
					set = append(set, v.Name)
				}
				removed, err = q.DeleteAppEnvExcept(ctx, sqlc.DeleteAppEnvExceptParams{AppID: app.ID, Keep: keep})
				return err
			})
			var he huma.StatusError
			if errors.As(err, &he) {
				return nil, err
			} else if err != nil {
				s.Log.Error("app.env", "err", err)
				return nil, errInternal()
			}
			out := &envOut{}
			if out.Body.Items, err = s.listEnv(ctx, app.ID); err != nil {
				return nil, err
			}
			changed := len(set) > 0 || len(removed) > 0
			meta := map[string]any{"account": a.Name, "app": app.Name, "set": nonNil(set), "removed": nonNil(removed)}
			// A running app restarts with the new values; a deploy in
			// progress, or the first one, picks them up anyway.
			if changed && app.CurrentReleaseID != nil {
				if _, err := s.Q.StartAppDeploy(ctx, app.ID); err == nil {
					p, _ := s.active(ctx)
					job, err := s.Jobs.EnqueueAppSwitch(ctx, p.UserID, a.ID, app.ID, *app.CurrentReleaseID, jobs.ModeRestart)
					if err != nil {
						_ = s.Q.SetAppStatus(context.WithoutCancel(ctx), sqlc.SetAppStatusParams{ID: app.ID, Status: app.Status})
						return nil, errInternal()
					}
					jb := toJobBody(job)
					out.Body.Job, meta["job_id"] = &jb, job.ID.String()
				} else if !errors.Is(err, pgx.ErrNoRows) {
					return nil, errInternal()
				}
			}
			if changed {
				_ = s.Audit.Write(ctx, audit.Entry{Action: "app.env.update", TargetType: "app", TargetID: app.ID.String(), Metadata: meta})
			}
			return out, nil
		})
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return slices.Clip(s)
}
