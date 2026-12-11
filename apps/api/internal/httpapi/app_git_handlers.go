package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/gitkeys"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

// Repository access (PLAN P2-D5, P2-D6, Phase 2b step 8): an app's deploy
// key for private repositories over SSH, the Git server's pinned host key,
// and the webhook that deploys on push.

// webhookMaxBody caps a webhook delivery (push payloads list commits).
const webhookMaxBody = 1 << 20

// WebhookPath is where Git hosts deliver an app's pushes.
func WebhookPath(appID uuid.UUID) string { return "/api/v1/hooks/apps/" + appID.String() }

type deployKeyBody struct {
	PublicKey   string    `json:"public_key" doc:"Add this to the repository as a read-only deploy key"`
	Fingerprint string    `json:"fingerprint" example:"SHA256:..."`
	CreatedAt   time.Time `json:"created_at"`
}

type hostKeyBody struct {
	Key         string `json:"key" doc:"The Git server's host key, pinned on the first SSH deploy"`
	Fingerprint string `json:"fingerprint"`
}

type webhookBody struct {
	URL       string    `json:"url" doc:"Payload URL to give GitHub or GitLab (content type application/json)"`
	CreatedAt time.Time `json:"created_at"`
}

type GitAccessBody struct {
	SSH       bool           `json:"ssh" doc:"The repository URL uses SSH and needs the deploy key"`
	DeployKey *deployKeyBody `json:"deploy_key,omitempty"`
	HostKey   *hostKeyBody   `json:"host_key,omitempty" doc:"Set once an SSH deploy has pinned it"`
	Webhook   *webhookBody   `json:"webhook,omitempty" doc:"Set while deploy on push is on"`
}

func (s *Server) gitAccess(app sqlc.App) GitAccessBody {
	out := GitAccessBody{SSH: validate.IsSSHGitURL(app.GitUrl)}
	if app.DeployKeyPublic != nil && app.DeployKeyCreatedAt != nil {
		fp, _ := gitkeys.Fingerprint(*app.DeployKeyPublic)
		out.DeployKey = &deployKeyBody{PublicKey: *app.DeployKeyPublic, Fingerprint: fp, CreatedAt: *app.DeployKeyCreatedAt}
	}
	if app.GitHostKey != nil {
		fp, _ := gitkeys.Fingerprint(*app.GitHostKey)
		out.HostKey = &hostKeyBody{Key: *app.GitHostKey, Fingerprint: fp}
	}
	if app.WebhookSecretSealed != nil && app.WebhookCreatedAt != nil {
		origin := ""
		if s.Cfg != nil {
			origin = s.Cfg.Origin()
		}
		out.Webhook = &webhookBody{URL: origin + WebhookPath(app.ID), CreatedAt: *app.WebhookCreatedAt}
	}
	return out
}

func (s *Server) registerAppGit() {
	tags := []string{"apps"}
	type idIn struct {
		ID uuid.UUID `path:"id"`
	}
	type accessOut struct{ Body GitAccessBody }

	huma.Register(s.api, op("getAppGitAccess", http.MethodGet, "/api/v1/apps/{id}/git-access", "An app's deploy key, pinned host key and webhook", tags, false),
		func(ctx context.Context, in *idIn) (*accessOut, error) {
			app, _, err := s.loadAppFor(ctx, in.ID, false)
			if err != nil {
				return nil, err
			}
			return &accessOut{Body: s.gitAccess(app)}, nil
		})

	// change runs fn on the app under the account's lock and audits it.
	change := func(ctx context.Context, id uuid.UUID, action string, fn func(q *sqlc.Queries, app sqlc.App) (sqlc.App, map[string]any, error)) (sqlc.App, error) {
		app, a, err := s.loadAppFor(ctx, id, true)
		if err != nil {
			return app, err
		}
		if s.Keys == nil {
			return app, errInternal()
		}
		row, meta := app, map[string]any{}
		err = s.appChange(ctx, a, func(q *sqlc.Queries) error {
			var err error
			row, meta, err = fn(q, app)
			return err
		})
		if meta == nil {
			meta = map[string]any{}
		}
		meta["account"], meta["app"] = a.Name, app.Name
		result := "success"
		if err != nil {
			result = "failure"
		}
		_ = s.Audit.Write(ctx, audit.Entry{Action: action, TargetType: "app", TargetID: app.ID.String(), Result: result, Metadata: meta})
		return row, err
	}

	created := op("createAppDeployKey", http.MethodPost, "/api/v1/apps/{id}/deploy-key", "Make a new deploy key for the app (replaces the old one)", tags, false)
	created.DefaultStatus = http.StatusCreated
	huma.Register(s.api, created, func(ctx context.Context, in *idIn) (*accessOut, error) {
		row, err := change(ctx, in.ID, "app.deploy_key.create", func(q *sqlc.Queries, app sqlc.App) (sqlc.App, map[string]any, error) {
			k, err := gitkeys.NewDeployKey("orbiopanel-" + app.Name)
			if err != nil {
				return app, nil, err
			}
			sealed, err := s.Keys.Seal(k.Private, gitkeys.DeployKeyAAD(app.ID))
			if err != nil {
				return app, nil, err
			}
			row, err := q.SetAppDeployKey(ctx, sqlc.SetAppDeployKeyParams{ID: app.ID, Sealed: sealed, PublicKey: &k.Public})
			return row, map[string]any{"fingerprint": k.Fingerprint, "replaced": app.DeployKeySealed != nil}, err
		})
		if err != nil {
			return nil, err
		}
		return &accessOut{Body: s.gitAccess(row)}, nil
	})

	deleted := func(id, path, summary string) huma.Operation {
		o := op(id, http.MethodDelete, path, summary, tags, false)
		o.DefaultStatus = http.StatusOK
		return o
	}
	huma.Register(s.api, deleted("deleteAppDeployKey", "/api/v1/apps/{id}/deploy-key", "Remove the app's deploy key"),
		func(ctx context.Context, in *idIn) (*accessOut, error) {
			row, err := change(ctx, in.ID, "app.deploy_key.delete", func(q *sqlc.Queries, app sqlc.App) (sqlc.App, map[string]any, error) {
				row, err := q.ClearAppDeployKey(ctx, app.ID)
				return row, nil, err
			})
			if err != nil {
				return nil, err
			}
			return &accessOut{Body: s.gitAccess(row)}, nil
		})

	huma.Register(s.api, deleted("deleteAppGitHostKey", "/api/v1/apps/{id}/git-host-key", "Forget the Git server's pinned host key (the next deploy pins the key it sees)"),
		func(ctx context.Context, in *idIn) (*accessOut, error) {
			row, err := change(ctx, in.ID, "app.git_host_key.reset", func(q *sqlc.Queries, app sqlc.App) (sqlc.App, map[string]any, error) {
				meta := map[string]any{}
				if app.GitHostKey != nil {
					meta["fingerprint"], _ = gitkeys.Fingerprint(*app.GitHostKey)
				}
				row, err := q.ClearAppGitHostKey(ctx, app.ID)
				return row, meta, err
			})
			if err != nil {
				return nil, err
			}
			return &accessOut{Body: s.gitAccess(row)}, nil
		})

	type webhookOut struct {
		Body struct {
			GitAccessBody
			Secret string `json:"secret" doc:"Shown once: GitHub's webhook secret or GitLab's secret token"`
		}
	}
	hook := op("createAppWebhook", http.MethodPost, "/api/v1/apps/{id}/webhook", "Turn on push-to-deploy with a new secret (replaces the old one)", tags, false)
	hook.DefaultStatus = http.StatusCreated
	huma.Register(s.api, hook, func(ctx context.Context, in *idIn) (*webhookOut, error) {
		secret := ""
		row, err := change(ctx, in.ID, "app.webhook.create", func(q *sqlc.Queries, app sqlc.App) (sqlc.App, map[string]any, error) {
			var err error
			if secret, err = gitkeys.NewWebhookSecret(); err != nil {
				return app, nil, err
			}
			sealed, err := s.Keys.Seal([]byte(secret), gitkeys.WebhookAAD(app.ID))
			if err != nil {
				return app, nil, err
			}
			row, err := q.SetAppWebhook(ctx, sqlc.SetAppWebhookParams{ID: app.ID, Sealed: sealed})
			return row, map[string]any{"replaced": app.WebhookSecretSealed != nil}, err
		})
		if err != nil {
			return nil, err
		}
		out := &webhookOut{}
		out.Body.GitAccessBody, out.Body.Secret = s.gitAccess(row), secret
		return out, nil
	})
	huma.Register(s.api, deleted("deleteAppWebhook", "/api/v1/apps/{id}/webhook", "Turn off push-to-deploy"),
		func(ctx context.Context, in *idIn) (*accessOut, error) {
			row, err := change(ctx, in.ID, "app.webhook.delete", func(q *sqlc.Queries, app sqlc.App) (sqlc.App, map[string]any, error) {
				row, err := q.ClearAppWebhook(ctx, app.ID)
				return row, nil, err
			})
			if err != nil {
				return nil, err
			}
			return &accessOut{Body: s.gitAccess(row)}, nil
		})
}

// pushEvent is the part of GitHub's and GitLab's push payloads used here.
type pushEvent struct {
	Ref         string `json:"ref"`
	After       string `json:"after"`
	CheckoutSHA string `json:"checkout_sha"`
	Deleted     bool   `json:"deleted"`
}

func writeHookResult(w http.ResponseWriter, status int, body map[string]string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// appWebhook receives a push from GitHub or GitLab (P2-D6). There is no
// session and no CSRF token: the delivery proves itself with the app's
// secret, as GitHub's HMAC-SHA256 of the body (X-Hub-Signature-256) or as
// GitLab's token (X-Gitlab-Token), compared in constant time. Only pushes to
// the app's branch deploy, at the pushed commit.
func (s *Server) appWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := s.limit(ctx, ratelimit.WebhookPerIP, clientIP(r).String()); err != nil {
		writeProblem(w, http.StatusTooManyRequests, "rate_limited")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeProblem(w, http.StatusNotFound, "not_found")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, webhookMaxBody))
	if err != nil {
		writeProblem(w, http.StatusRequestEntityTooLarge, "body_too_large")
		return
	}
	app, err := s.Q.GetApp(ctx, id)
	if err != nil || app.WebhookSecretSealed == nil || s.Keys == nil {
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			s.Log.Error("webhook.load", "err", err)
		}
		writeProblem(w, http.StatusNotFound, "not_found")
		return
	}
	if err := s.limit(ctx, ratelimit.WebhookPerApp, app.ID.String()); err != nil {
		writeProblem(w, http.StatusTooManyRequests, "rate_limited")
		return
	}
	secret, err := s.Keys.Open(app.WebhookSecretSealed, gitkeys.WebhookAAD(app.ID))
	if err != nil {
		s.Log.Error("webhook.open_secret", "app_id", app.ID, "err", err)
		writeProblem(w, http.StatusInternalServerError, "internal_error")
		return
	}
	provider, event := "", ""
	switch {
	case r.Header.Get("X-Hub-Signature-256") != "":
		mac := hmac.New(sha256.New, secret)
		mac.Write(body)
		want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if !hmac.Equal([]byte(r.Header.Get("X-Hub-Signature-256")), []byte(want)) {
			writeProblem(w, http.StatusUnauthorized, "bad_signature")
			return
		}
		provider, event = "github", r.Header.Get("X-GitHub-Event")
	case r.Header.Get("X-Gitlab-Token") != "":
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Gitlab-Token")), secret) != 1 {
			writeProblem(w, http.StatusUnauthorized, "bad_signature")
			return
		}
		provider, event = "gitlab", r.Header.Get("X-Gitlab-Event")
	default:
		writeProblem(w, http.StatusUnauthorized, "bad_signature")
		return
	}
	switch {
	case provider == "github" && event == "ping":
		writeHookResult(w, http.StatusOK, map[string]string{"result": "pong"})
		return
	case (provider == "github" && event != "push") || (provider == "gitlab" && event != "Push Hook"):
		writeHookResult(w, http.StatusOK, map[string]string{"result": "ignored", "reason": "not_a_push"})
		return
	}
	// GitHub can send the JSON as a form field instead (content type
	// application/x-www-form-urlencoded); the signature covers the body.
	payload := body
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		form, err := url.ParseQuery(string(body))
		if err != nil {
			writeProblem(w, http.StatusBadRequest, "bad_payload")
			return
		}
		payload = []byte(form.Get("payload"))
	}
	var ev pushEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		writeProblem(w, http.StatusBadRequest, "bad_payload")
		return
	}
	commit := ev.After
	if provider == "gitlab" && ev.CheckoutSHA != "" {
		commit = ev.CheckoutSHA
	}
	switch {
	case ev.Ref != "refs/heads/"+app.GitBranch:
		writeHookResult(w, http.StatusOK, map[string]string{"result": "ignored", "reason": "other_branch"})
		return
	case ev.Deleted || strings.Trim(commit, "0") == "":
		writeHookResult(w, http.StatusOK, map[string]string{"result": "ignored", "reason": "branch_deleted"})
		return
	case !commitRe.MatchString(commit):
		writeProblem(w, http.StatusBadRequest, "bad_payload")
		return
	}
	code, job, err := s.webhookDeploy(ctx, app, commit, provider, r.Header)
	if err != nil {
		writeProblem(w, code, err.Error())
		return
	}
	writeHookResult(w, http.StatusAccepted, map[string]string{"result": "deploying", "job_id": job.String(), "commit": commit})
}

// webhookDeploy starts a deploy of commit for a webhook; the job belongs to
// the account's owner, and the audit entry has no user.
func (s *Server) webhookDeploy(ctx context.Context, app sqlc.App, commit, provider string, h http.Header) (int, uuid.UUID, error) {
	a, err := s.Q.GetHostingAccount(ctx, app.AccountID)
	if err != nil {
		return http.StatusNotFound, uuid.Nil, errors.New("not_found")
	}
	meta := map[string]any{"account": a.Name, "app": app.Name, "trigger": "webhook", "provider": provider, "commit": commit}
	if d := h.Get("X-GitHub-Delivery"); d != "" && len(d) <= 64 {
		meta["delivery"] = d
	}
	fail := func(status int, code string) (int, uuid.UUID, error) {
		meta["reason"] = code
		_ = s.Audit.Write(ctx, audit.Entry{Action: "app.deploy", TargetType: "app", TargetID: app.ID.String(), Result: audit.Error, Metadata: meta})
		return status, uuid.Nil, errors.New(code)
	}
	if a.Status != "active" {
		return fail(http.StatusConflict, "account_suspended")
	}
	if validate.IsSSHGitURL(app.GitUrl) && app.DeployKeySealed == nil {
		return fail(http.StatusConflict, "deploy_key_required")
	}
	if err := s.checkRuntimeVersion(ctx, app.Runtime, app.RuntimeVersion); err != nil {
		var he huma.StatusError
		if errors.As(err, &he) {
			return fail(he.GetStatus(), he.Error())
		}
		return fail(http.StatusBadGateway, "agent_unavailable")
	}
	if _, err := s.Q.StartAppDeploy(ctx, app.ID); errors.Is(err, pgx.ErrNoRows) {
		return fail(http.StatusConflict, "app_busy")
	} else if err != nil {
		return fail(http.StatusInternalServerError, "internal_error")
	}
	job, err := s.Jobs.EnqueueAppDeploy(ctx, a.OwnerID, a.ID, app.ID, commit)
	if err != nil {
		_ = s.Q.SetAppStatus(context.WithoutCancel(ctx), sqlc.SetAppStatusParams{ID: app.ID, Status: app.Status})
		return fail(http.StatusInternalServerError, "internal_error")
	}
	meta["job_id"] = job.ID.String()
	_ = s.Audit.Write(ctx, audit.Entry{Action: "app.deploy", TargetType: "app", TargetID: app.ID.String(), Metadata: meta})
	return http.StatusAccepted, job.ID, nil
}
