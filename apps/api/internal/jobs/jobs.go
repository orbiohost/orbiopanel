// Package jobs runs anything slower than ~1 s in the background (Asynq),
// records progress and logs in Postgres, and streams them live over Redis
// pub/sub to WebSocket clients.
package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// Task type names.
const (
	TypeDiagnostics   = "system:diagnostics"
	TypePasswordReset = "email:password_reset"
	TypeAccountApply  = "account:apply"
	TypeReconcile     = "system:reconcile"
	TypeDbExport      = "database:export"
	TypeDbImport      = "database:import"
)

// Job statuses.
const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
)

// Event is what WebSocket clients receive.
type Event struct {
	Type     string    `json:"type"` // "log" | "status"
	ID       int64     `json:"id,omitempty"`
	At       time.Time `json:"at,omitzero"`
	Level    string    `json:"level,omitempty"`
	Line     string    `json:"line,omitempty"`
	Status   string    `json:"status,omitempty"`
	Progress int32     `json:"progress,omitempty"`
	Error    string    `json:"error,omitempty"`
}

// Channel returns the pub/sub channel for a job.
func Channel(id uuid.UUID) string { return "job:" + id.String() }

// Client enqueues jobs.
type Client struct {
	q *sqlc.Queries
	a *asynq.Client
}

// NewClient returns a Client.
func NewClient(q *sqlc.Queries, a *asynq.Client) *Client { return &Client{q: q, a: a} }

type jobPayload struct {
	JobID     uuid.UUID `json:"job_id"`
	AccountID uuid.UUID `json:"account_id,omitzero"`
	// PackageID: apply the limits of every account of this package.
	PackageID uuid.UUID `json:"package_id,omitzero"`
	// SiteID is set when a site change started the account apply; failure
	// notifications then link to the site.
	SiteID uuid.UUID `json:"site_id,omitzero"`
	// DatabaseID and Path: a database export (Path is the new file) or
	// import (Path is the dump), relative to the account home.
	DatabaseID uuid.UUID `json:"database_id,omitzero"`
	Path       string    `json:"path,omitempty"`
	// Wp: a WordPress job's inputs (SiteID names the site).
	Wp *wpPayload `json:"wp,omitempty"`
	// App: an app job's inputs.
	App *appPayload `json:"app,omitempty"`
	// Backup: a backup or restore job's inputs.
	Backup *backupPayload `json:"backup,omitempty"`
	// Malware: a scan's inputs.
	Malware *malwarePayload `json:"malware,omitempty"`
}

// enqueue creates a job row owned by owner and queues its task. A job that
// cannot be queued is marked failed straight away.
func (c *Client) enqueue(ctx context.Context, owner uuid.UUID, kind string, p jobPayload, timeout time.Duration) (sqlc.Job, error) {
	job, err := c.q.CreateJob(ctx, sqlc.CreateJobParams{OwnerID: owner, Kind: kind})
	if err != nil {
		return job, err
	}
	p.JobID = job.ID
	b, _ := json.Marshal(p)
	_, err = c.a.EnqueueContext(ctx, asynq.NewTask(kind, b),
		asynq.MaxRetry(0), asynq.Timeout(timeout), asynq.TaskID(job.ID.String()))
	if err != nil {
		msg := "could not queue job"
		_ = c.q.FinishJob(context.WithoutCancel(ctx), sqlc.FinishJobParams{ID: job.ID, Status: StatusFailed, Error: &msg})
	}
	return job, err
}

// EnqueueDiagnostics creates a job row owned by owner and queues it.
func (c *Client) EnqueueDiagnostics(ctx context.Context, owner uuid.UUID) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeDiagnostics, jobPayload{}, 2*time.Minute)
}

// EnqueueAccountApply queues a job that brings one hosting account on the
// server in line with its row (desired_status). The job belongs to owner,
// the user who asked for the change.
func (c *Client) EnqueueAccountApply(ctx context.Context, owner, accountID uuid.UUID) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeAccountApply, jobPayload{AccountID: accountID}, 15*time.Minute)
}

// EnqueueSiteApply queues the same account apply for a change to one of its
// sites or domains. The account's whole web server config is rewritten, so
// concurrent changes to two sites cannot lose each other.
func (c *Client) EnqueueSiteApply(ctx context.Context, owner, accountID, siteID uuid.UUID) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeAccountApply, jobPayload{AccountID: accountID, SiteID: siteID}, 15*time.Minute)
}

// EnqueueReconcile queues a check of every hosting account against the server.
func (c *Client) EnqueueReconcile(ctx context.Context, owner uuid.UUID) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeReconcile, jobPayload{}, 30*time.Minute)
}

// EnqueueDbExport queues a dump of a database to path in its account home.
func (c *Client) EnqueueDbExport(ctx context.Context, owner, accountID, databaseID uuid.UUID, path string) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeDbExport, jobPayload{AccountID: accountID, DatabaseID: databaseID, Path: path}, dbJobTimeout)
}

// EnqueueDbImport queues running the dump at path against a database.
func (c *Client) EnqueueDbImport(ctx context.Context, owner, accountID, databaseID uuid.UUID, path string) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeDbImport, jobPayload{AccountID: accountID, DatabaseID: databaseID, Path: path}, dbJobTimeout)
}

type resetPayload struct {
	UserID uuid.UUID `json:"user_id"`
	// Invite sends a new user's first link instead, which lasts longer.
	Invite bool `json:"invite,omitempty"`
}

// EnqueuePasswordReset queues a reset email. The token is created by the
// worker, so it never sits in the queue.
func (c *Client) EnqueuePasswordReset(ctx context.Context, userID uuid.UUID) error {
	return c.enqueueLink(ctx, resetPayload{UserID: userID})
}

// EnqueueInvite queues the email with which a new user chooses a password.
func (c *Client) EnqueueInvite(ctx context.Context, userID uuid.UUID) error {
	return c.enqueueLink(ctx, resetPayload{UserID: userID, Invite: true})
}

func (c *Client) enqueueLink(ctx context.Context, p resetPayload) error {
	b, _ := json.Marshal(p)
	_, err := c.a.EnqueueContext(ctx, asynq.NewTask(TypePasswordReset, b), asynq.MaxRetry(3), asynq.Timeout(time.Minute))
	return err
}

// Recorder writes job progress and logs and publishes them live.
type Recorder struct {
	q   *sqlc.Queries
	rdb redis.UniversalClient
	id  uuid.UUID
}

// NewRecorder returns a Recorder for one job.
func NewRecorder(q *sqlc.Queries, rdb redis.UniversalClient, id uuid.UUID) *Recorder {
	return &Recorder{q: q, rdb: rdb, id: id}
}

func (r *Recorder) publish(ctx context.Context, e Event) {
	b, _ := json.Marshal(e)
	_ = r.rdb.Publish(ctx, Channel(r.id), b).Err()
}

// Log appends a line (truncated to 4 KiB, control characters removed).
func (r *Recorder) Log(ctx context.Context, level, format string, args ...any) {
	if r == nil {
		return // a background task with no job to log to
	}
	line := sanitizeLine(fmt.Sprintf(format, args...))
	row, err := r.q.InsertJobLog(ctx, sqlc.InsertJobLogParams{JobID: r.id, Level: level, Line: line})
	if err != nil {
		return
	}
	r.publish(ctx, Event{Type: "log", ID: row.ID, At: row.At, Level: level, Line: line})
}

// Start marks the job running.
func (r *Recorder) Start(ctx context.Context) {
	_ = r.q.StartJob(ctx, r.id)
	r.publish(ctx, Event{Type: "status", Status: StatusRunning})
}

// Progress records percent complete.
func (r *Recorder) Progress(ctx context.Context, pct int32) {
	_ = r.q.SetJobProgress(ctx, sqlc.SetJobProgressParams{ID: r.id, Progress: pct})
	r.publish(ctx, Event{Type: "status", Status: StatusRunning, Progress: pct})
}

// Finish records the final status.
func (r *Recorder) Finish(ctx context.Context, err error) {
	ctx = context.WithoutCancel(ctx)
	if err == nil {
		_ = r.q.FinishJob(ctx, sqlc.FinishJobParams{ID: r.id, Status: StatusSucceeded})
		r.publish(ctx, Event{Type: "status", Status: StatusSucceeded, Progress: 100})
		return
	}
	msg := sanitizeLine(err.Error())
	_ = r.q.FinishJob(ctx, sqlc.FinishJobParams{ID: r.id, Status: StatusFailed, Error: &msg})
	r.publish(ctx, Event{Type: "status", Status: StatusFailed, Error: msg})
}

func sanitizeLine(s string) string {
	s = strings.ToValidUTF8(s, "?")
	var b strings.Builder
	for _, c := range s {
		if c == '\t' || c >= 0x20 && c != 0x7f {
			b.WriteRune(c)
		}
		if b.Len() >= 4000 {
			break
		}
	}
	out := b.String()
	for !utf8.ValidString(out) {
		out = out[:len(out)-1]
	}
	return out
}
