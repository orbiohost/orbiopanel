package jobs

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/auth"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/crypto"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/dnscheck"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/mail"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/pdns"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

// ResetTokenTTL is how long a password reset link stays valid.
const ResetTokenTTL = 30 * time.Minute

// InviteTTL is how long a new user's first link stays valid.
const InviteTTL = 72 * time.Hour

// Worker holds the dependencies of task handlers.
type Worker struct {
	Pool  *pgxpool.Pool
	Q     *sqlc.Queries
	Redis redis.UniversalClient
	Agent *agentclient.Client
	// DNS is PowerDNS's API (nil: DNS hosting off); deleting an account
	// removes its zones there.
	DNS *pdns.Client
	// Jobs queues jobs the worker starts itself (scheduled backups).
	Jobs      *Client
	Mail      mail.Sender
	Audit     *audit.Writer
	Log       *slog.Logger
	PublicURL string
	// ServerIPs and Resolver drive the DNS check of new domains. A nil
	// Resolver means the system resolver.
	ServerIPs []netip.Addr
	Resolver  dnscheck.Resolver
	// Keys opens uploaded certificate keys. EdgeTLSAddr is Caddy's HTTPS
	// listener, where the served certificates are checked; Probe replaces
	// that check in tests.
	Keys        *crypto.Keyring
	EdgeTLSAddr string
	Probe       func(ctx context.Context, host string) (*x509.Certificate, error)

	// edgeSynced is set once the edge config has been re-sent after the
	// worker started (stats need the per-host metrics a newer agent adds).
	edgeSynced atomic.Bool
}

func (w *Worker) resolver() dnscheck.Resolver {
	if w.Resolver != nil {
		return w.Resolver
	}
	return net.DefaultResolver
}

// Mux registers handlers.
func (w *Worker) Mux() *asynq.ServeMux {
	m := asynq.NewServeMux()
	m.HandleFunc(TypeDiagnostics, w.diagnostics)
	m.HandleFunc(TypePasswordReset, w.passwordReset)
	m.HandleFunc(TypeAccountApply, w.accountApply)
	m.HandleFunc(TypeReconcile, w.reconcile)
	m.HandleFunc(TypeLimitsApply, w.limitsApply)
	m.HandleFunc(TypeCertCheck, w.certCheck)
	m.HandleFunc(TypeCronCollect, w.cronCollect)
	m.HandleFunc(TypeStatsCollect, w.statsCollect)
	m.HandleFunc(TypeStatsHourly, w.statsHourly)
	m.HandleFunc(TypeDbExport, w.dbJob)
	m.HandleFunc(TypeDbImport, w.dbJob)
	m.HandleFunc(TypeBackupRun, w.backupJob)
	m.HandleFunc(TypeBackupRestore, w.backupJob)
	m.HandleFunc(TypeBackupSchedule, w.backupSchedule)
	m.HandleFunc(TypeFirewallSync, w.firewallSync)
	m.HandleFunc(TypeMailSync, w.mailSync)
	m.HandleFunc(TypeMalwareScan, w.malwareScan)
	m.HandleFunc(TypeMalwareSchedule, w.malwareSchedule)
	for _, t := range []string{TypeAppDeploy, TypeAppEdge, TypeAppRemove} {
		m.HandleFunc(t, w.appJob)
	}
	for _, t := range []string{TypeWpInstall, TypeWpScan, TypeWpUpdate, TypeWpLsCache, TypeWpPurge} {
		m.HandleFunc(t, w.wpJob)
	}
	return m
}

func (w *Worker) diagnostics(ctx context.Context, t *asynq.Task) error {
	var p jobPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %w", asynq.SkipRetry, err)
	}
	job, err := w.Q.GetJob(ctx, p.JobID)
	if err != nil {
		return fmt.Errorf("%w: job %s: %w", asynq.SkipRetry, p.JobID, err)
	}
	ctx = reqctx.With(ctx, &reqctx.Info{RequestID: "job-" + job.ID.String()[:8], Principal: &reqctx.Principal{UserID: job.OwnerID}})
	rec := NewRecorder(w.Q, w.Redis, job.ID)
	rec.Start(ctx)

	err = w.runDiagnostics(ctx, rec)
	rec.Finish(ctx, err)

	title := "Diagnostics passed"
	result := audit.Success
	if err != nil {
		title, result = "Diagnostics failed", audit.Error
	}
	link := "/settings/diagnostics?job=" + job.ID.String()
	_ = w.Q.CreateNotification(context.WithoutCancel(ctx), sqlc.CreateNotificationParams{
		UserID: job.OwnerID, Kind: "job", Title: title, Body: "System diagnostics finished.", Link: &link,
	})
	_ = w.Audit.Write(ctx, audit.Entry{Action: "system.diagnostics.finish", TargetType: "job", TargetID: job.ID.String(), Result: result})
	return nil // failure is recorded on the job; no Asynq retry
}

func (w *Worker) runDiagnostics(ctx context.Context, rec *Recorder) error {
	var failed []string
	check := func(name string, pct int32, fn func(context.Context) (string, error)) {
		start := time.Now()
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		detail, err := fn(cctx)
		cancel()
		ms := time.Since(start).Milliseconds()
		if err != nil {
			rec.Log(ctx, "error", "✗ %s failed after %d ms: %v", name, ms, err)
			failed = append(failed, name)
		} else {
			rec.Log(ctx, "info", "✓ %s OK (%d ms) %s", name, ms, detail)
		}
		rec.Progress(ctx, pct)
	}

	rec.Log(ctx, "info", "Starting system diagnostics")
	check("PostgreSQL", 25, func(c context.Context) (string, error) {
		var version string
		if err := w.Pool.QueryRow(c, "SELECT current_setting('server_version')").Scan(&version); err != nil {
			return "", err
		}
		return "server " + version, nil
	})
	check("Redis", 50, func(c context.Context) (string, error) {
		info, err := w.Redis.Info(c, "server").Result()
		if err != nil {
			return "", err
		}
		for _, l := range strings.Split(info, "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "redis_version:"); ok {
				return "server " + v, nil
			}
		}
		return "", nil
	})
	check("Root agent", 75, func(c context.Context) (string, error) {
		si, err := w.Agent.SystemInfo(c)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("agent %s on %s (%s, kernel %s)", si.GetAgentVersion(), si.GetHostname(), si.GetOsPrettyName(), si.GetKernelRelease()), nil
	})
	check("Audit chain", 100, func(c context.Context) (string, error) {
		n, broken, err := audit.Verify(c, w.Q)
		if err != nil {
			return "", err
		}
		if broken != 0 {
			return "", fmt.Errorf("hash chain broken at entry %d", broken)
		}
		return fmt.Sprintf("%d entries verified", n), nil
	})
	if len(failed) > 0 {
		return fmt.Errorf("%d check(s) failed: %s", len(failed), strings.Join(failed, ", "))
	}
	rec.Log(ctx, "info", "All checks passed")
	return nil
}

func (w *Worker) passwordReset(ctx context.Context, t *asynq.Task) error {
	var p resetPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %w", asynq.SkipRetry, err)
	}
	u, err := w.Q.GetUserByID(ctx, p.UserID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && u.Status != "active") {
		return nil
	}
	if err != nil {
		return err
	}
	ttl := ResetTokenTTL
	if p.Invite {
		if u.PasswordHash != nil {
			return nil // joined in the meantime
		}
		ttl = InviteTTL
	}
	token := auth.NewToken()
	if err := w.Q.CreatePasswordResetToken(ctx, sqlc.CreatePasswordResetTokenParams{
		UserID: u.ID, TokenHash: auth.HashToken(token), ExpiresAt: time.Now().Add(ttl),
	}); err != nil {
		return err
	}
	// The token travels in the URL fragment, which browsers never send to servers
	// or put in Referer headers; the page posts it in the request body.
	link := w.PublicURL + "/reset-password#token=" + token
	subject, body := mail.PasswordReset(u.Locale, u.Name, link, ttl)
	if p.Invite {
		subject, body = mail.Invite(u.Locale, u.Name, u.Email, w.PublicURL, link, ttl)
	}
	if err := w.Mail.Send(ctx, u.Email, subject, body); err != nil {
		w.Log.Error("mail.password_reset.failed", "user_id", u.ID, "err", err)
		return err
	}
	return nil
}
