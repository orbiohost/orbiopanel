// Package httpapi exposes the REST API (Huma on chi) and WebSocket endpoints.
package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/auth"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/config"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/crypto"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/pdns"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

// Version is reported in the OpenAPI document.
var Version = "0.1.0"

// Deps are the server's collaborators. Nil fields are allowed only for
// building the OpenAPI document.
type Deps struct {
	Cfg      *config.Config
	Pool     *pgxpool.Pool
	Q        *sqlc.Queries
	Redis    redis.UniversalClient
	Sessions *auth.SessionStore
	Hasher   *auth.Hasher
	Keys     *crypto.Keyring
	Limiter  *ratelimit.Limiter
	Audit    *audit.Writer
	Agent    *agentclient.Client
	Jobs     *jobs.Client
	// DNS is PowerDNS's API; nil when DNS hosting is off.
	DNS *pdns.Client
	// MailDNS looks up mail records; nil means the configured resolver.
	MailDNS MailResolver
	Log     *slog.Logger
}

// Server holds dependencies plus derived keys.
type Server struct {
	Deps
	csrfKey   []byte
	backupKey []byte
	wa        *webauthn.WebAuthn
	api       huma.API
	now       func() time.Time
	mailUse   mailUseCache
}

// ReauthWindow is how long a step-up re-authentication counts.
const ReauthWindow = 5 * time.Minute

// New builds the HTTP handler.
func New(d Deps) (*Server, http.Handler, error) {
	s := &Server{Deps: d, now: time.Now}
	if d.Keys != nil {
		s.csrfKey = d.Keys.DeriveKey("csrf")
		s.backupKey = d.Keys.DeriveKey("backup-codes")
	}
	if d.Cfg != nil {
		wa, err := webauthn.New(&webauthn.Config{
			RPID:          d.Cfg.PublicURL.Hostname(),
			RPDisplayName: "Orbiopanel",
			RPOrigins:     []string{d.Cfg.Origin()},
		})
		if err != nil {
			return nil, nil, err
		}
		s.wa = wa
	}

	r := chi.NewRouter()
	r.Use(s.recoverer, s.requestInfo, s.securityHeaders, s.accessLog, s.loadSession, s.csrfGuard)

	cfg := huma.DefaultConfig("Orbiopanel API", Version)
	cfg.OpenAPIPath = "" // served by `orbiopanel-api openapi`, not at runtime
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	cfg.CreateHooks = nil // no $schema links in bodies
	cfg.RejectUnknownQueryParameters = true
	cfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"session": {Type: "apiKey", In: "cookie", Name: auth.SessionCookie},
		"csrf":    {Type: "apiKey", In: "header", Name: "X-CSRF-Token"},
	}
	s.api = humachi.New(r, cfg)

	s.registerHealth()
	s.registerAuth()
	s.registerMFA()
	s.registerPasskeys()
	s.registerMe()
	s.registerSystem()
	s.registerUsers()
	s.registerAccounts()
	s.registerPackages()
	s.registerResellers()
	s.registerSites()
	s.registerFiles()
	s.registerDatabases()
	s.registerWordPress()
	s.registerTerminal()
	s.registerCron()
	s.registerStats()
	s.registerApps()
	s.registerAppGit()
	s.registerDNS()
	s.registerMail()
	s.registerBackups()
	s.registerSecurity()
	s.registerMalware()
	s.registerCrowdSec()
	// Raw handlers: streamed downloads and upload chunks are not JSON.
	r.Get("/api/v1/accounts/{id}/files/download", s.filesDownload)
	r.Put("/api/v1/accounts/{id}/files/uploads/{upload_id}", s.filesUploadChunk)
	r.Get("/ws/v1/jobs/{id}", s.wsJob)
	r.Get("/ws/v1/accounts/{id}/terminal", s.wsTerminal)
	r.Get("/ws/v1/apps/{id}/logs", s.wsAppLogs)
	// Git hosts deliver pushes here: no session, the secret proves them.
	r.Post("/api/v1/hooks/apps/{id}", s.appWebhook)
	r.NotFound(func(w http.ResponseWriter, _ *http.Request) { writeProblem(w, http.StatusNotFound, "not_found") })
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusMethodNotAllowed, "method_not_allowed")
	})
	return s, r, nil
}

// OpenAPI returns the generated document.
func (s *Server) OpenAPI() *huma.OpenAPI { return s.api.OpenAPI() }

// ---------- middleware ----------

func writeProblem(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	// Encoded, not concatenated: the body stays valid JSON whatever code holds.
	_ = json.NewEncoder(w).Encode(struct {
		Status int    `json:"status"`
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}{status, http.StatusText(status), code})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler { //nolint:errorlint // sentinel comparison as documented
					panic(v)
				}
				s.Log.Error("panic", "request_id", reqctx.From(r.Context()).RequestID, "panic", v, "stack", string(debug.Stack()))
				writeProblem(w, http.StatusInternalServerError, "internal_error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func newRequestID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// clientIP trusts X-Forwarded-For only from a loopback peer (the edge proxy
// or Next.js on the same host) and then takes the right-most entry, which is
// the one the proxy appended.
func clientIP(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	peer = peer.Unmap()
	if peer.IsLoopback() {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if a, err := netip.ParseAddr(strings.TrimSpace(parts[len(parts)-1])); err == nil {
				return a.Unmap()
			}
		}
	}
	return peer
}

func (s *Server) requestInfo(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := &reqctx.Info{RequestID: newRequestID(), IP: clientIP(r), UserAgent: r.UserAgent(), W: w}
		if len(info.UserAgent) > 512 {
			info.UserAgent = info.UserAgent[:512]
		}
		w.Header().Set("X-Request-ID", info.RequestID)
		next.ServeHTTP(w, r.WithContext(reqctx.With(r.Context(), info)))
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		if s.Cfg != nil && s.Cfg.PublicURL.Scheme == "https" {
			h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains; preload")
		}
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sr := &statusRecorder{ResponseWriter: w}
		info := reqctx.From(r.Context())
		info.W = sr
		next.ServeHTTP(sr, r)
		if sr.status == 0 {
			sr.status = http.StatusOK
		}
		// Path only: query strings could carry identifiers and never carry secrets by design.
		s.Log.Info("http", "request_id", info.RequestID, "method", r.Method, "path", r.URL.Path,
			"status", sr.status, "ms", time.Since(start).Milliseconds(), "ip", info.IP.String())
	})
}

func (s *Server) loadSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(auth.SessionCookie)
		if err == nil && c.Value != "" && s.Sessions != nil {
			p, err := s.Sessions.Load(r.Context(), c.Value)
			switch {
			case err == nil:
				reqctx.From(r.Context()).Principal = p
			case errors.Is(err, auth.ErrNoSession):
				http.SetCookie(w, auth.ClearCookie())
			default:
				s.Log.Error("session.load", "err", err)
				writeProblem(w, http.StatusServiceUnavailable, "unavailable")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) csrfBinding(p *reqctx.Principal) []byte {
	if p == nil {
		return auth.AnonBinding
	}
	return p.TokenHash
}

// sameOrigin checks the Origin header (or Sec-Fetch-Site when Origin is absent).
func (s *Server) sameOrigin(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" {
		return s.Cfg != nil && o == s.Cfg.Origin()
	}
	return r.Header.Get("Sec-Fetch-Site") == "same-origin"
}

// csrfGuard protects every state-changing request with an Origin check plus a
// session-bound token in X-CSRF-Token. Cross-origin JavaScript can neither
// read the token nor send the custom header without a CORS preflight, which
// this server never approves.
func (s *Server) csrfGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			next.ServeHTTP(w, r)
			return
		case http.MethodOptions:
			// No CORS: never answer preflights with allow headers.
			writeProblem(w, http.StatusForbidden, "cors_forbidden")
			return
		}
		// Webhooks come from Git hosts, not browsers: no session or token,
		// each delivery is checked against the app's secret instead.
		if strings.HasPrefix(r.URL.Path, "/api/v1/hooks/") {
			next.ServeHTTP(w, r)
			return
		}
		p := reqctx.From(r.Context()).Principal
		if !s.sameOrigin(r) || !auth.CheckCSRFToken(s.csrfKey, s.csrfBinding(p), r.Header.Get("X-CSRF-Token")) {
			writeProblem(w, http.StatusForbidden, "csrf_failed")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ---------- helpers used by handlers ----------

func apiErr(status int, code string) error { return huma.NewError(status, code) }

var (
	errUnauthorized   = func() error { return apiErr(http.StatusUnauthorized, "unauthorized") }
	errForbidden      = func() error { return apiErr(http.StatusForbidden, "forbidden") }
	errReauthRequired = func() error { return apiErr(http.StatusForbidden, "reauth_required") }
	errInternal       = func() error { return apiErr(http.StatusInternalServerError, "internal_error") }
	errNotFound       = func() error { return apiErr(http.StatusNotFound, "not_found") }
)

func errTooMany(retry time.Duration) error {
	return huma.ErrorWithHeaders(apiErr(http.StatusTooManyRequests, "rate_limited"),
		http.Header{"Retry-After": {itoa(int(retry.Seconds()) + 1)}})
}

// active returns the principal of a fully authenticated session or 401.
func (s *Server) active(ctx context.Context) (*reqctx.Principal, error) {
	p := reqctx.From(ctx).Principal
	if p == nil || p.State != reqctx.StateActive {
		return nil, errUnauthorized()
	}
	return p, nil
}

// requireReauth demands a step-up within ReauthWindow.
func (s *Server) requireReauth(p *reqctx.Principal) error {
	if !p.RecentlyReauthenticated(ReauthWindow, s.now()) {
		return errReauthRequired()
	}
	return nil
}

// limit applies a rate-limit rule. Redis errors fail closed.
func (s *Server) limit(ctx context.Context, rule ratelimit.Rule, subject string) error {
	ok, retry, err := s.Limiter.Allow(ctx, rule, subject)
	if err != nil {
		s.Log.Error("ratelimit", "rule", rule.Name, "err", err)
		return apiErr(http.StatusServiceUnavailable, "unavailable")
	}
	if !ok {
		return errTooMany(retry)
	}
	return nil
}

// op builds an Operation with the defaults every endpoint shares.
func op(id, method, path, summary string, tags []string, public bool) huma.Operation {
	o := huma.Operation{
		OperationID:  id,
		Method:       method,
		Path:         path,
		Summary:      summary,
		Tags:         tags,
		MaxBodyBytes: 64 << 10,
	}
	// One requirement object = all listed schemes are needed together.
	req := map[string][]string{}
	if !public {
		req["session"] = []string{}
	}
	if method != http.MethodGet && method != http.MethodHead {
		req["csrf"] = []string{}
	}
	if len(req) > 0 {
		o.Security = []map[string][]string{req}
	}
	return o
}
