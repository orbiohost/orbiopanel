package httpapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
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

// Deploys, releases and domains of apps (PLAN §15, Phase 2a step 2).

// maxDomainsPerApp bounds an app's domains.
const maxDomainsPerApp = 20

var commitRe = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

type releaseBody struct {
	ID            uuid.UUID  `json:"id"`
	Number        int32      `json:"number"`
	CommitSHA     string     `json:"commit_sha" doc:"Empty until the clone has finished"`
	CommitMessage string     `json:"commit_message"`
	Status        string     `json:"status" enum:"building,ready,failed,live,retired,pruned" doc:"retired: kept for rollback; pruned: its folder was removed"`
	Error         string     `json:"error,omitempty" doc:"Why the release failed, readable"`
	JobID         *uuid.UUID `json:"job_id" doc:"The deploy job, with its build log"`
	CreatedAt     time.Time  `json:"created_at"`
	StartedAt     *time.Time `json:"started_at" doc:"When it went live"`
	FinishedAt    *time.Time `json:"finished_at"`
}

func toRelease(r sqlc.AppRelease) releaseBody {
	b := releaseBody{
		ID: r.ID, Number: r.Number, CommitMessage: r.CommitMessage, Status: r.Status, JobID: r.JobID,
		CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
	}
	if r.CommitSha != nil {
		b.CommitSHA = *r.CommitSha
	}
	if r.Error != nil {
		b.Error = jobs.DeployError(*r.Error)
	}
	return b
}

type appJobOut struct {
	Body struct {
		App appBody `json:"app"`
		Job jobBody `json:"job"`
	}
}

func (s *Server) appDomains(ctx context.Context, app sqlc.App) ([]domainBody, error) {
	ds, err := s.Q.ListAppDomains(ctx, &app.ID)
	if err != nil {
		return nil, errInternal()
	}
	out := make([]domainBody, 0, len(ds))
	for _, d := range ds {
		var cert *sqlc.Certificate
		if c, err := s.Q.GetCertificate(ctx, d.ID); err == nil {
			cert = &c
		}
		out = append(out, toDomainBody(d, cert))
	}
	return out, nil
}

func (s *Server) registerAppDeploys() {
	tags := []string{"apps"}
	accepted := func(id, method, path, summary string) huma.Operation {
		o := op(id, method, path, summary, tags, false)
		o.DefaultStatus = http.StatusAccepted
		return o
	}

	type deployIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Commit string `json:"commit,omitempty" maxLength:"64" doc:"A full commit SHA on the app's branch; empty: the branch's newest commit"`
		}
	}
	huma.Register(s.api, accepted("deployApp", http.MethodPost, "/api/v1/apps/{id}/deploy", "Build the app's branch and switch to it when healthy"),
		func(ctx context.Context, in *deployIn) (*appJobOut, error) {
			if in.Body.Commit != "" && !commitRe.MatchString(in.Body.Commit) {
				return nil, apiErr(http.StatusUnprocessableEntity, "invalid_commit")
			}
			app, a, err := s.loadAppAs(ctx, in.ID, authz.AppDeploy, ratelimit.DeployPerUser)
			if err != nil {
				return nil, err
			}
			if validate.IsSSHGitURL(app.GitUrl) && app.DeployKeySealed == nil {
				return nil, apiErr(http.StatusConflict, "deploy_key_required")
			}
			if err := s.checkRuntimeVersion(ctx, app.Runtime, app.RuntimeVersion); err != nil {
				return nil, err
			}
			row, err := s.Q.StartAppDeploy(ctx, app.ID)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, apiErr(http.StatusConflict, "app_busy")
			} else if err != nil {
				return nil, errInternal()
			}
			p, _ := s.active(ctx)
			job, err := s.Jobs.EnqueueAppDeploy(ctx, p.UserID, a.ID, app.ID, in.Body.Commit)
			if err != nil {
				_ = s.Q.SetAppStatus(context.WithoutCancel(ctx), sqlc.SetAppStatusParams{ID: app.ID, Status: app.Status})
				return nil, errInternal()
			}
			meta := map[string]any{"account": a.Name, "app": app.Name, "job_id": job.ID.String(), "git_url": app.GitUrl, "git_branch": app.GitBranch}
			if in.Body.Commit != "" {
				meta["commit"] = in.Body.Commit
			}
			_ = s.Audit.Write(ctx, audit.Entry{Action: "app.deploy", TargetType: "app", TargetID: app.ID.String(), Metadata: meta})
			out := &appJobOut{}
			out.Body.App, out.Body.Job = toApp(row), toJobBody(job)
			return out, nil
		})

	type rollbackIn struct {
		ID        uuid.UUID `path:"id"`
		ReleaseID uuid.UUID `path:"release_id"`
	}
	huma.Register(s.api, accepted("rollbackApp", http.MethodPost, "/api/v1/apps/{id}/releases/{release_id}/rollback", "Start a kept release again and switch to it when healthy"),
		func(ctx context.Context, in *rollbackIn) (*appJobOut, error) {
			app, a, err := s.loadAppAs(ctx, in.ID, authz.AppDeploy, ratelimit.DeployPerUser)
			if err != nil {
				return nil, err
			}
			rel, err := s.Q.GetAppReleaseFor(ctx, sqlc.GetAppReleaseForParams{ID: in.ReleaseID, AppID: app.ID})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, errNotFound()
			} else if err != nil {
				return nil, errInternal()
			}
			if rel.Status != "retired" {
				return nil, apiErr(http.StatusConflict, "release_not_available")
			}
			if err := s.checkRuntimeVersion(ctx, app.Runtime, app.RuntimeVersion); err != nil {
				return nil, err
			}
			row, err := s.Q.StartAppDeploy(ctx, app.ID)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, apiErr(http.StatusConflict, "app_busy")
			} else if err != nil {
				return nil, errInternal()
			}
			p, _ := s.active(ctx)
			job, err := s.Jobs.EnqueueAppSwitch(ctx, p.UserID, a.ID, app.ID, rel.ID, jobs.ModeRollback)
			if err != nil {
				_ = s.Q.SetAppStatus(context.WithoutCancel(ctx), sqlc.SetAppStatusParams{ID: app.ID, Status: app.Status})
				return nil, errInternal()
			}
			_ = s.Audit.Write(ctx, audit.Entry{Action: "app.rollback", TargetType: "app", TargetID: app.ID.String(), Metadata: map[string]any{
				"account": a.Name, "app": app.Name, "job_id": job.ID.String(), "release": rel.Number,
			}})
			out := &appJobOut{}
			out.Body.App, out.Body.Job = toApp(row), toJobBody(job)
			return out, nil
		})

	type idIn struct {
		ID uuid.UUID `path:"id"`
	}
	type releasesOut struct {
		Body struct {
			Items []releaseBody `json:"items" doc:"Newest first, at most 50"`
		}
	}
	huma.Register(s.api, op("listAppReleases", http.MethodGet, "/api/v1/apps/{id}/releases", "An app's releases", tags, false),
		func(ctx context.Context, in *idIn) (*releasesOut, error) {
			app, _, err := s.loadAppFor(ctx, in.ID, false)
			if err != nil {
				return nil, err
			}
			rows, err := s.Q.ListAppReleases(ctx, app.ID)
			if err != nil {
				return nil, errInternal()
			}
			out := &releasesOut{}
			out.Body.Items = make([]releaseBody, 0, len(rows))
			for _, r := range rows {
				out.Body.Items = append(out.Body.Items, toRelease(r))
			}
			return out, nil
		})

	type domainsOut struct {
		Body struct {
			Items []domainBody `json:"items"`
		}
	}
	huma.Register(s.api, op("listAppDomains", http.MethodGet, "/api/v1/apps/{id}/domains", "An app's domains", tags, false),
		func(ctx context.Context, in *idIn) (*domainsOut, error) {
			app, _, err := s.loadAppFor(ctx, in.ID, false)
			if err != nil {
				return nil, err
			}
			out := &domainsOut{}
			out.Body.Items, err = s.appDomains(ctx, app)
			return out, err
		})

	// changeAppDomains runs fn in a transaction holding the account lock,
	// then queues the edge update.
	changeAppDomains := func(ctx context.Context, app sqlc.App, a sqlc.HostingAccount, action string, meta map[string]any, fn func(q *sqlc.Queries) error) (*appJobOut, error) {
		err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
			q := s.Q.WithTx(tx)
			if _, err := q.LockHostingAccount(ctx, a.ID); err != nil {
				return err
			}
			return fn(q)
		})
		var he huma.StatusError
		switch {
		case errors.As(err, &he):
			return nil, err
		case isUniqueViolation(err):
			return nil, apiErr(http.StatusConflict, "domain_taken")
		case err != nil:
			s.Log.Error("app.domains", "err", err)
			return nil, errInternal()
		}
		p, _ := s.active(ctx)
		job, err := s.Jobs.EnqueueAppEdge(ctx, p.UserID, a.ID, app.ID)
		if err != nil {
			return nil, errInternal()
		}
		meta["account"], meta["app"], meta["job_id"] = a.Name, app.Name, job.ID.String()
		_ = s.Audit.Write(ctx, audit.Entry{Action: action, TargetType: "app", TargetID: app.ID.String(), Metadata: meta})
		out := &appJobOut{}
		out.Body.App, out.Body.Job = toApp(app), toJobBody(job)
		return out, nil
	}

	type addIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Name   string `json:"name" minLength:"1" maxLength:"253" example:"api.example.com"`
			AddWWW bool   `json:"add_www,omitempty" doc:"Also add www.<name>"`
		}
	}
	huma.Register(s.api, accepted("addAppDomain", http.MethodPost, "/api/v1/apps/{id}/domains", "Point a domain at an app"),
		func(ctx context.Context, in *addIn) (*appJobOut, error) {
			names, err := s.domainNames(in.Body.Name, in.Body.AddWWW)
			if err != nil {
				return nil, err
			}
			app, a, err := s.loadAppFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			return changeAppDomains(ctx, app, a, "app.domain.add", map[string]any{"names": names}, func(q *sqlc.Queries) error {
				n, err := q.CountAppDomains(ctx, &app.ID)
				if err != nil {
					return err
				}
				if int(n)+len(names) > maxDomainsPerApp {
					return apiErr(http.StatusConflict, "domain_limit_reached")
				}
				for _, name := range names {
					if _, err := q.CreateAppDomain(ctx, sqlc.CreateAppDomainParams{AppID: &app.ID, Name: name}); err != nil {
						return err
					}
				}
				return nil
			})
		})

	type delIn struct {
		ID       uuid.UUID `path:"id"`
		DomainID uuid.UUID `path:"domain_id"`
	}
	huma.Register(s.api, accepted("deleteAppDomain", http.MethodDelete, "/api/v1/apps/{id}/domains/{domain_id}", "Stop pointing a domain at an app"),
		func(ctx context.Context, in *delIn) (*appJobOut, error) {
			app, a, err := s.loadAppFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			d, err := s.Q.GetDomain(ctx, in.DomainID)
			if err != nil || d.AppID == nil || *d.AppID != app.ID {
				return nil, errNotFound()
			}
			return changeAppDomains(ctx, app, a, "app.domain.delete", map[string]any{"name": d.Name}, func(q *sqlc.Queries) error {
				return q.DeleteDomain(ctx, d.ID)
			})
		})
}
