// Package ratelimit implements fixed-window counters in Redis.
package ratelimit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/redis/go-redis/v9"
)

// Rule is a limit of N events per Window.
type Rule struct {
	Name   string
	Limit  int64
	Window time.Duration
}

// Common rules. Keys are hashed so emails/IPs are never stored in clear in Redis.
var (
	LoginPerIP      = Rule{"login_ip", 20, time.Minute}
	LoginPerAccount = Rule{"login_acct", 5, time.Minute}
	MFAPerSession   = Rule{"mfa_sess", 5, 10 * time.Minute}
	ResetPerEmail   = Rule{"reset_email", 3, time.Hour}
	ResetPerIP      = Rule{"reset_ip", 10, time.Hour}
	PasskeyPerIP    = Rule{"passkey_ip", 30, time.Minute}
	ReauthPerSess   = Rule{"reauth_sess", 5, 5 * time.Minute}
	ExpensivePerUsr = Rule{"expensive_user", 10, time.Minute}
	// CertPerAccount bounds certificate requests and uploads per hosting
	// account, so one account cannot burn the server's ACME rate limits.
	CertPerAccount = Rule{"cert_account", 20, time.Hour}
	// FilesPerUser bounds file manager calls (listing, reading, changes);
	// upload chunks count separately so a large upload is not cut short.
	FilesPerUser   = Rule{"files_user", 300, time.Minute}
	UploadsPerUser = Rule{"upload_user", 600, time.Minute}
	// ArchivesPerUser bounds zipping and unzipping, which can take minutes.
	ArchivesPerUser = Rule{"archive_user", 10, time.Minute}
	// DatabasesPerUser bounds database changes (create, drop, grants,
	// password resets); each one runs statements as MariaDB's root.
	DatabasesPerUser = Rule{"db_user", 60, time.Minute}
	// WordPressPerUser bounds WordPress jobs, which download from
	// wordpress.org and run PHP; the agent runs one per site at a time.
	WordPressPerUser = Rule{"wp_user", 30, time.Minute}
	// TerminalPerUser bounds terminal opens (each starts a process in a
	// container); one terminal per user per account is open at a time.
	TerminalPerUser = Rule{"terminal_user", 10, time.Minute}
	// CronPerUser bounds cron job changes; each one rewrites the account's
	// crontab through the agent.
	CronPerUser = Rule{"cron_user", 60, time.Minute}
	// UsersPerUser bounds changes to panel users, and InvitesPerUser the
	// emails they send to addresses somebody typed.
	UsersPerUser   = Rule{"users_user", 60, time.Minute}
	InvitesPerUser = Rule{"invites_user", 30, time.Hour}
	// DNSPerUser bounds DNS changes; each one rewrites a zone in PowerDNS.
	DNSPerUser = Rule{"dns_user", 120, time.Minute}
	// MailPerUser bounds mail changes; each one hashes a password or reloads
	// the mail server.
	MailPerUser = Rule{"mail_user", 60, time.Minute}
	// BackupPerUser bounds backup runs, restores and snapshot browsing (each
	// starts a container).
	BackupPerUser = Rule{"backup_user", 30, time.Minute}
	// SecurityPerUser bounds firewall changes (each rebuilds the table).
	SecurityPerUser = Rule{"security_user", 30, time.Minute}
	// MalwarePerUser bounds scans and quarantines.
	MalwarePerUser = Rule{"malware_user", 30, time.Minute}
	// AppPerUser bounds app creates, changes and deletes.
	AppPerUser = Rule{"app_user", 60, time.Minute}
	// DeployPerUser bounds deploys; each one runs a build of up to 15 minutes.
	DeployPerUser = Rule{"deploy_user", 10, time.Minute}
	// AppLogsPerUser bounds opening live app logs (the page reconnects
	// after each deploy).
	AppLogsPerUser = Rule{"app_logs_user", 30, time.Minute}
	// Webhook deliveries (no session): per sending address and per app.
	WebhookPerIP  = Rule{"webhook_ip", 60, time.Minute}
	WebhookPerApp = Rule{"webhook_app", 20, time.Minute}
)

// Limiter checks rules against Redis.
type Limiter struct{ rdb redis.UniversalClient }

// New returns a Limiter.
func New(rdb redis.UniversalClient) *Limiter { return &Limiter{rdb: rdb} }

// INCR, and set the expiry only when the key is new, atomically.
var script = redis.NewScript(`
local n = redis.call("INCR", KEYS[1])
if n == 1 then redis.call("PEXPIRE", KEYS[1], ARGV[1]) end
return {n, redis.call("PTTL", KEYS[1])}
`)

func keyFor(r Rule, subject string) string {
	h := sha256.Sum256([]byte(subject))
	return "rl:" + r.Name + ":" + hex.EncodeToString(h[:16])
}

// Allow records one event and reports whether it is within the limit,
// plus how long until the window resets.
func (l *Limiter) Allow(ctx context.Context, r Rule, subject string) (bool, time.Duration, error) {
	res, err := script.Run(ctx, l.rdb, []string{keyFor(r, subject)}, r.Window.Milliseconds()).Int64Slice()
	if err != nil {
		return false, 0, err
	}
	return res[0] <= r.Limit, time.Duration(res[1]) * time.Millisecond, nil
}

// Reset clears a counter (e.g. per-account login counter after success).
func (l *Limiter) Reset(ctx context.Context, r Rule, subject string) error {
	return l.rdb.Del(ctx, keyFor(r, subject)).Err()
}
