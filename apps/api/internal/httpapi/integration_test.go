//go:build integration

// Integration tests: the real HTTP handler against real Postgres and Redis.
// Run with `make test-go-integration` (needs `make dev-up migrate`).
// They use the orbio_app role, exactly like the running API.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/auth"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/config"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/crypto"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/pdns"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
)

// startFakeAgent serves agent on a Unix socket and returns a client for it.
func startFakeAgent(t *testing.T, agent agentv1.AgentServiceServer) *agentclient.Client {
	t.Helper()
	dir, err := os.MkdirTemp("", "orbio-agent-") // short: socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := dir + "/agent.sock"
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	gs := grpc.NewServer(grpc.MaxRecvMsgSize(6 << 20))
	agentv1.RegisterAgentServiceServer(gs, agent)
	go func() { _ = gs.Serve(l) }()
	t.Cleanup(gs.Stop)
	c, err := agentclient.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

const testPassword = "correct horse battery staple 42"

// testJobsDB is the Redis database integration tests queue jobs in.
const testJobsDB = 15

type env struct {
	t   *testing.T
	srv *httptest.Server
	// origin is the panel's public origin. It names the host "localhost"
	// because passkeys (WebAuthn) need a domain, not an IP; requests still
	// go to srv.URL on 127.0.0.1.
	origin string
	pool   *pgxpool.Pool
	q      *sqlc.Queries
	rdb    *redis.Client
	lim    *ratelimit.Limiter
	// jobs is the Redis database the queue writes to (no worker reads it).
	jobs *redis.Client
	// keys is the server's keyring, for workers the tests run.
	keys *crypto.Keyring
}

var ipCounter atomic.Uint32

// testDNS, when a test sets it before newEnv, is the PowerDNS client the
// server uses (nil: DNS hosting off).
var testDNS *pdns.Client

// testMailDNS is the same for the public DNS that the mail checks ask.
var testMailDNS MailResolver

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvWith(t, nil)
}

// newEnvWith is newEnv with agent serving the agent's gRPC API on a Unix
// socket (nil: no agent).
func newEnvWith(t *testing.T, agent agentv1.AgentServiceServer) *env {
	t.Helper()
	if os.Getenv("ORBIO_INTEGRATION") != "1" {
		t.Skip("set ORBIO_INTEGRATION=1 (make test-go-integration)")
	}
	ctx := context.Background()
	ts := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(ts.Listener.Addr().String())
	origin := "https://localhost:" + port
	t.Setenv("ORBIO_PUBLIC_URL", origin)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	opt, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		t.Fatal(err)
	}
	rdb := redis.NewClient(opt)
	t.Cleanup(func() { _ = rdb.Close() })
	line, _ := crypto.GenerateKeyLine(1)
	keys, _ := crypto.ParseKeyring([]byte(line))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := sqlc.New(pool)
	lim := ratelimit.New(rdb)
	// Jobs go to Redis database 15, where no worker listens: a dev worker
	// that happens to run must not act on test accounts.
	jopt := *opt
	jopt.DB = testJobsDB
	jrdb := redis.NewClient(&jopt)
	aclient := asynq.NewClientFromRedisClient(jrdb)
	t.Cleanup(func() { _ = jrdb.FlushDB(context.Background()).Err(); _ = jrdb.Close() })
	var ac *agentclient.Client
	if agent != nil {
		ac = startFakeAgent(t, agent)
	}
	_, h, err := New(Deps{
		Cfg: cfg, Pool: pool, Q: q, Redis: rdb, Agent: ac,
		Sessions: auth.NewSessionStore(q, rdb, cfg.SessionIdle, cfg.SessionAbsolute),
		Hasher:   auth.NewHasher(2), Keys: keys, Limiter: lim, Audit: audit.New(pool, log), Log: log,
		Jobs: jobs.NewClient(q, aclient), DNS: testDNS, MailDNS: testMailDNS,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts.Config.Handler = h
	ts.StartTLS()
	t.Cleanup(ts.Close)
	return &env{t: t, srv: ts, origin: origin, pool: pool, q: q, rdb: rdb, lim: lim, jobs: jrdb, keys: keys}
}

// createUser inserts a user directly (there is no sign-up endpoint).
func (e *env) createUser(role string) (sqlc.User, string) {
	e.t.Helper()
	email := fmt.Sprintf("it-%s@example.com", uuid.NewString()[:13])
	h, err := auth.NewHasher(1).Hash(context.Background(), testPassword)
	if err != nil {
		e.t.Fatal(err)
	}
	u, err := e.q.CreateUser(context.Background(), sqlc.CreateUserParams{Email: email, Name: "Integration", Role: role, PasswordHash: &h})
	if err != nil {
		e.t.Fatal(err)
	}
	return u, email
}

// browser is a cookie-keeping client that behaves like the web app: it
// sends Origin and the CSRF token on unsafe requests. Each browser gets its
// own client IP (via X-Forwarded-For from loopback) so rate limits do not
// leak between tests.
type browser struct {
	e    *env
	c    *http.Client
	csrf string
	ip   string
}

func (e *env) browser() *browser {
	jar, _ := cookiejar.New(nil)
	// srv.Client() returns one shared client: copy it so each browser keeps
	// its own cookies.
	c := &http.Client{Transport: e.srv.Client().Transport, Jar: jar}
	n := ipCounter.Add(1)
	return &browser{e: e, c: c, ip: fmt.Sprintf("198.51.%d.%d", (n>>8)&255, n&255)}
}

func (b *browser) do(method, path string, body any) (int, map[string]any) {
	b.e.t.Helper()
	if method != http.MethodGet && b.csrf == "" {
		_, r := b.do(http.MethodGet, "/api/v1/auth/csrf", nil)
		b.csrf, _ = r["csrf_token"].(string)
	}
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, b.e.srv.URL+path, rd)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", b.ip)
	if method != http.MethodGet {
		req.Header.Set("Origin", b.e.origin)
		req.Header.Set("X-CSRF-Token", b.csrf)
	}
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	if tok, ok := out["csrf_token"].(string); ok {
		b.csrf = tok // login, MFA and logout rotate the token with the session
	}
	return res.StatusCode, out
}

func (b *browser) must(want int, method, path string, body any) map[string]any {
	b.e.t.Helper()
	got, out := b.do(method, path, body)
	if got != want {
		b.e.t.Fatalf("%s %s: got %d want %d: %v", method, path, got, want, out)
	}
	return out
}

func (b *browser) login(email string) map[string]any {
	b.e.t.Helper()
	return b.must(200, "POST", "/api/v1/auth/login", map[string]string{"email": email, "password": testPassword})
}

func (b *browser) sessionCookie() string {
	u, _ := url.Parse(b.e.srv.URL)
	for _, c := range b.c.Jar.Cookies(u) {
		if c.Name == auth.SessionCookie {
			return c.Value
		}
	}
	return ""
}

// expireReauth moves the session's last authentication 10 minutes back and
// drops its cache entry, as if the user had been idle-but-active that long.
func (e *env) expireReauth(b *browser) {
	e.t.Helper()
	ctx := context.Background()
	hash := auth.HashToken(b.sessionCookie())
	if _, err := e.pool.Exec(ctx, "UPDATE sessions SET reauth_at = now() - interval '10 minutes' WHERE token_hash = $1", hash); err != nil {
		e.t.Fatal(err)
	}
	auth.NewSessionStore(e.q, e.rdb, time.Hour, time.Hour).Invalidate(ctx, hash)
}

func TestPasswordLoginRotatesSessionAndLogout(t *testing.T) {
	e := newEnv(t)
	_, email := e.createUser(authz.RoleUser)
	b := e.browser()

	b.must(401, "GET", "/api/v1/me", nil)
	if r := b.login(email); r["status"] != "ok" {
		t.Fatalf("login: %v", r)
	}
	first := b.sessionCookie()
	me := b.must(200, "GET", "/api/v1/me", nil)
	if me["email"] != email {
		t.Fatalf("me: %v", me)
	}
	// Logging in again issues a new session id (no fixation).
	b.login(email)
	if b.sessionCookie() == first || b.sessionCookie() == "" {
		t.Fatal("session token was not rotated on login")
	}
	b.must(200, "POST", "/api/v1/auth/logout", nil)
	b.must(401, "GET", "/api/v1/me", nil)
}

func TestTOTPEnrolmentLoginReplayAndBackupCodes(t *testing.T) {
	e := newEnv(t)
	_, email := e.createUser(authz.RoleUser)
	b := e.browser()
	b.login(email)

	// Enrolment is a sensitive action. A fresh login counts as recent
	// authentication for 5 minutes, so age it to see the step-up demanded.
	e.expireReauth(b)
	if code, r := b.do("POST", "/api/v1/me/totp/setup", nil); code != 403 || r["detail"] != "reauth_required" {
		t.Fatalf("want reauth_required, got %d %v", code, r)
	}
	b.must(401, "POST", "/api/v1/auth/reauth", map[string]string{"password": "not my password"})
	b.must(204, "POST", "/api/v1/auth/reauth", map[string]string{"password": testPassword})
	setup := b.must(200, "POST", "/api/v1/me/totp/setup", nil)
	secret, _ := setup["secret"].(string)
	now := time.Now()
	code, _ := totp.GenerateCode(secret, now)
	conf := b.must(200, "POST", "/api/v1/me/totp/confirm", map[string]string{"code": code})
	codes, _ := conf["codes"].([]any)
	if len(codes) != auth.BackupCodeCount {
		t.Fatalf("want %d backup codes, got %v", auth.BackupCodeCount, conf)
	}

	// A new sign-in now stops at the second factor.
	b2 := e.browser()
	if r := b2.login(email); r["status"] != "mfa_required" {
		t.Fatalf("want mfa_required, got %v", r)
	}
	b2.must(401, "GET", "/api/v1/me", nil) // pending sessions cannot use the API
	// The code already used for enrolment must not work again (replay).
	b2.must(401, "POST", "/api/v1/auth/login/totp", map[string]string{"code": code})
	next, _ := totp.GenerateCode(secret, now.Add(30*time.Second))
	if r := b2.must(200, "POST", "/api/v1/auth/login/totp", map[string]string{"code": next}); r["status"] != "ok" {
		t.Fatalf("totp login: %v", r)
	}
	b2.must(200, "GET", "/api/v1/me", nil)

	// Backup codes work once each.
	bc, _ := codes[0].(string)
	b3 := e.browser()
	b3.login(email)
	b3.must(200, "POST", "/api/v1/auth/login/backup-code", map[string]string{"code": strings.ToLower(bc)})
	b4 := e.browser()
	b4.login(email)
	b4.must(401, "POST", "/api/v1/auth/login/backup-code", map[string]string{"code": bc})
}

func TestSessionListAndRevoke(t *testing.T) {
	e := newEnv(t)
	_, email := e.createUser(authz.RoleUser)
	a, other := e.browser(), e.browser()
	a.login(email)
	other.login(email)

	list := a.must(200, "GET", "/api/v1/me/sessions", nil)
	items, _ := list["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("want 2 sessions, got %v", list)
	}
	var otherID string
	for _, it := range items {
		m := it.(map[string]any)
		if m["current"] == false {
			otherID, _ = m["id"].(string)
		}
	}
	a.must(204, "DELETE", "/api/v1/me/sessions/"+otherID, nil)
	other.must(401, "GET", "/api/v1/me", nil) // revoked immediately, despite the Redis cache
	a.must(200, "GET", "/api/v1/me", nil)
}

func TestUsersCannotTouchEachOther(t *testing.T) {
	e := newEnv(t)
	_, emailA := e.createUser(authz.RoleUser)
	_, emailB := e.createUser(authz.RoleUser)
	a, b := e.browser(), e.browser()
	a.login(emailA)
	b.login(emailB)

	bSessions := b.must(200, "GET", "/api/v1/me/sessions", nil)["items"].([]any)
	bSession := bSessions[0].(map[string]any)["id"].(string)
	// A cannot revoke B's session, and the answer does not reveal that it exists.
	a.must(404, "DELETE", "/api/v1/me/sessions/"+bSession, nil)
	b.must(200, "GET", "/api/v1/me", nil)

	// Customers cannot use admin-only system endpoints.
	a.must(403, "GET", "/api/v1/system/info", nil)
	a.must(403, "POST", "/api/v1/system/diagnostics", nil)
}

func TestLockoutAfterRepeatedFailures(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	u, email := e.createUser(authz.RoleUser)
	b := e.browser()
	for i := 0; i < 5; i++ {
		b.must(401, "POST", "/api/v1/auth/login", map[string]string{"email": email, "password": "wrong password here"})
	}
	// The per-account rate limit now also applies.
	if code, r := b.do("POST", "/api/v1/auth/login", map[string]string{"email": email, "password": testPassword}); code != 429 {
		t.Fatalf("want 429 from the account rate limit, got %d %v", code, r)
	}
	got, err := e.q.GetUserByID(ctx, u.ID)
	if err != nil || got.LockedUntil == nil || !got.LockedUntil.After(time.Now()) {
		t.Fatalf("account not locked: %+v %v", got.LockedUntil, err)
	}
	// Even with the rate limit cleared, the right password is refused while
	// locked, with the same answer as a wrong password.
	_ = e.lim.Reset(ctx, ratelimit.LoginPerAccount, email)
	if code, r := b.do("POST", "/api/v1/auth/login", map[string]string{"email": email, "password": testPassword}); code != 401 || r["detail"] != "invalid_credentials" {
		t.Fatalf("locked account: got %d %v", code, r)
	}
}

func TestAuditLogIsAppendOnlyAndChained(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	_, email := e.createUser(authz.RoleUser)
	e.browser().login(email) // writes audit entries

	for _, stmt := range []string{
		"UPDATE audit_log SET action = 'x' WHERE id = (SELECT max(id) FROM audit_log)",
		"DELETE FROM audit_log WHERE id = (SELECT max(id) FROM audit_log)",
		"TRUNCATE audit_log",
	} {
		if _, err := e.pool.Exec(ctx, stmt); err == nil {
			t.Errorf("%q succeeded as the app role; the audit log must be append-only", stmt)
		}
	}
	checked, brokenAt, err := audit.Verify(ctx, e.q)
	if err != nil || brokenAt != 0 || checked == 0 {
		t.Fatalf("audit chain: checked=%d brokenAt=%d err=%v", checked, brokenAt, err)
	}
}

func TestSessionCookieAttributes(t *testing.T) {
	e := newEnv(t)
	_, email := e.createUser(authz.RoleUser)
	b := e.browser()
	b.do("GET", "/api/v1/auth/csrf", nil)
	body, _ := json.Marshal(map[string]string{"email": email, "password": testPassword})
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", e.origin)
	req.Header.Set("X-CSRF-Token", b.csrf)
	req.Header.Set("X-Forwarded-For", b.ip)
	res, err := b.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	raw := res.Header.Get("Set-Cookie")
	for _, want := range []string{auth.SessionCookie + "=", "Path=/", "HttpOnly", "Secure", "SameSite=Strict"} {
		if !strings.Contains(raw, want) {
			t.Errorf("Set-Cookie %q lacks %q", raw, want)
		}
	}
	if strings.Contains(raw, "Domain=") {
		t.Errorf("__Host- cookies must not set Domain: %q", raw)
	}
}
