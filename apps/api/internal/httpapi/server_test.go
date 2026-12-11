package httpapi

import (
	"encoding/json"
	"io"

	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/auth"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/config"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/crypto"
)

// Operations reachable without a session. Anything not listed here must
// reject an anonymous caller before touching any state.
var publicOps = map[string]bool{
	"healthz": true, "readyz": true, "getCsrfToken": true, "login": true, "logout": true,
	"forgotPassword": true, "resetPassword": true, "passkeyLoginOptions": true, "passkeyLoginVerify": true,
}

func testServer(t *testing.T) (*Server, http.Handler, *config.Config) {
	t.Helper()
	t.Setenv("ORBIO_PUBLIC_URL", "https://panel.example.com")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	line, _ := crypto.GenerateKeyLine(1)
	keys, _ := crypto.ParseKeyring([]byte(line))
	s, h, err := New(Deps{Cfg: cfg, Keys: keys, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	return s, h, cfg
}

var paramRe = regexp.MustCompile(`\{[a-z_]+\}`)

func TestEveryProtectedOperationRejectsAnonymous(t *testing.T) {
	s, h, cfg := testServer(t)
	anonCSRF := auth.NewCSRFToken(s.csrfKey, auth.AnonBinding)
	count := 0
	for path, item := range s.OpenAPI().Paths {
		for method, op := range map[string]*huma.Operation{
			"GET": item.Get, "POST": item.Post, "PATCH": item.Patch, "DELETE": item.Delete, "PUT": item.Put,
		} {
			if op == nil {
				continue
			}
			id := op.OperationID
			if publicOps[id] {
				continue
			}
			count++
			url := paramRe.ReplaceAllString(path, "0190f5a4-1c2b-7d3e-8f40-123456789abc")
			body := exampleBody(t, s, op)

			// 1. No CSRF token at all: state-changing requests stop at the CSRF guard.
			req := httptest.NewRequest(method, url, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", cfg.Origin())
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if method == "GET" {
				if rr.Code != http.StatusUnauthorized {
					t.Errorf("%s %s (%s): anonymous GET got %d, want 401: %s", method, path, id, rr.Code, rr.Body)
				}
				continue
			}
			if rr.Code != http.StatusForbidden {
				t.Errorf("%s %s (%s): no CSRF got %d, want 403", method, path, id, rr.Code)
			}

			// 2. Valid anonymous CSRF token: must still be rejected for lack of a session.
			req = httptest.NewRequest(method, url, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", cfg.Origin())
			req.Header.Set("X-CSRF-Token", anonCSRF)
			rr = httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != http.StatusUnauthorized {
				t.Errorf("%s %s (%s): anonymous with CSRF got %d, want 401: %s", method, path, id, rr.Code, rr.Body)
			}
		}
	}
	if count < 25 {
		t.Fatalf("only %d protected operations checked; route table changed?", count)
	}
}

// Every {param} in a route must be bound on every operation of that route.
// Huma silently skips path tags on embedded unexported structs, which would
// leave the handler with a zero ID.
func TestPathParamsDeclared(t *testing.T) {
	s, _, _ := testServer(t)
	for path, item := range s.OpenAPI().Paths {
		want := paramRe.FindAllString(path, -1)
		for _, op := range []*huma.Operation{item.Get, item.Post, item.Patch, item.Delete, item.Put} {
			if op == nil {
				continue
			}
			for _, w := range want {
				name := strings.Trim(w, "{}")
				found := false
				for _, p := range op.Parameters {
					if p.In == "path" && p.Name == name {
						found = true
					}
				}
				if !found {
					t.Errorf("%s (%s): path parameter %q not bound", path, op.OperationID, name)
				}
			}
		}
	}
}

// exampleBody builds a minimal request body that passes schema validation,
// so the test exercises the handler's own authentication check.
func exampleBody(t *testing.T, s *Server, op *huma.Operation) string {
	t.Helper()
	if op.RequestBody == nil {
		return ""
	}
	mt := op.RequestBody.Content["application/json"]
	if mt == nil || mt.Schema == nil {
		return "{}"
	}
	b, err := json.Marshal(exampleValue(s.OpenAPI().Components.Schemas, mt.Schema))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exampleValue(reg huma.Registry, sc *huma.Schema) any {
	if sc.Ref != "" {
		sc = reg.SchemaFromRef(sc.Ref)
	}
	if len(sc.Enum) > 0 {
		return sc.Enum[0]
	}
	if len(sc.Examples) > 0 {
		return sc.Examples[0]
	}
	switch sc.Type {
	case "object":
		out := map[string]any{}
		for _, name := range sc.Required {
			out[name] = exampleValue(reg, sc.Properties[name])
		}
		return out
	case "array":
		return []any{}
	case "boolean":
		return false
	case "integer", "number":
		return 1
	default:
		n := 1
		if sc.MinLength != nil && *sc.MinLength > 0 {
			n = *sc.MinLength
		}
		return strings.Repeat("x", n)
	}
}

func TestCSRFAndOriginGuard(t *testing.T) {
	s, h, cfg := testServer(t)
	tok := auth.NewCSRFToken(s.csrfKey, auth.AnonBinding)
	cases := []struct {
		name   string
		origin string
		site   string
		token  string
		want   int
	}{
		{"cross-origin with token", "https://evil.example", "", tok, http.StatusForbidden},
		{"no origin, cross-site fetch", "", "cross-site", tok, http.StatusForbidden},
		{"no origin, no fetch metadata", "", "", tok, http.StatusForbidden},
		{"same origin, forged token", cfg.Origin(), "", "AAAAAAAAAAAAAAAAAAAAAA.AAAA", http.StatusForbidden},
		{"same origin, valid token", cfg.Origin(), "", tok, http.StatusOK},
		{"fetch metadata same-origin, valid token", "", "same-origin", tok, http.StatusOK},
	}
	for _, c := range cases {
		req := httptest.NewRequest("POST", "/api/v1/auth/logout", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		if c.site != "" {
			req.Header.Set("Sec-Fetch-Site", c.site)
		}
		req.Header.Set("X-CSRF-Token", c.token)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != c.want {
			t.Errorf("%s: got %d want %d (%s)", c.name, rr.Code, c.want, rr.Body)
		}
	}
}

func TestNoCORSAndSecurityHeaders(t *testing.T) {
	_, h, _ := testServer(t)
	req := httptest.NewRequest("OPTIONS", "/api/v1/me", nil)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Access-Control-Request-Method", "POST")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden || rr.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("preflight must be refused: %d %v", rr.Code, rr.Header())
	}

	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/api/v1/healthz", nil))
	want := map[string]string{
		"X-Content-Type-Options":    "nosniff",
		"X-Frame-Options":           "DENY",
		"Referrer-Policy":           "no-referrer",
		"Cache-Control":             "no-store",
		"Content-Security-Policy":   "default-src 'none'; frame-ancestors 'none'",
		"Strict-Transport-Security": "max-age=63072000; includeSubDomains; preload",
	}
	for k, v := range want {
		if got := rr.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if rr.Header().Get("X-Request-ID") == "" {
		t.Error("missing X-Request-ID")
	}
}

func TestUnknownFieldsAndOversizeBodiesRejected(t *testing.T) {
	s, h, cfg := testServer(t)
	tok := auth.NewCSRFToken(s.csrfKey, auth.AnonBinding)
	send := func(body string) int {
		req := httptest.NewRequest("POST", "/api/v1/auth/password/forgot", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", cfg.Origin())
		req.Header.Set("X-CSRF-Token", tok)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr.Code
	}
	if c := send(`{"email":"a@b.com","admin":true}`); c != http.StatusUnprocessableEntity {
		t.Errorf("unknown field: got %d, want 422", c)
	}
	if c := send(`{"email":"` + strings.Repeat("a", 70<<10) + `"}`); c != http.StatusRequestEntityTooLarge {
		t.Errorf("oversize body: got %d, want 413", c)
	}
}

func TestReadyzLoopbackOnly(t *testing.T) {
	_, h, _ := testServer(t)
	req := httptest.NewRequest("GET", "/api/v1/readyz", nil)
	req.RemoteAddr = "203.0.113.9:4444"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("readyz from public IP: %d", rr.Code)
	}
}

func TestClientIP(t *testing.T) {
	cases := []struct{ remote, xff, want string }{
		{"203.0.113.9:1", "", "203.0.113.9"},
		{"203.0.113.9:1", "1.2.3.4", "203.0.113.9"},    // untrusted peer: XFF ignored
		{"127.0.0.1:1", "1.2.3.4", "1.2.3.4"},          // trusted proxy
		{"127.0.0.1:1", "6.6.6.6, 1.2.3.4", "1.2.3.4"}, // spoofed left entry ignored
		{"[::1]:1", "2001:db8::1", "2001:db8::1"},
		{"127.0.0.1:1", "garbage", "127.0.0.1"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := clientIP(r); got != netip.MustParseAddr(c.want) {
			t.Errorf("%s / %q: got %s want %s", c.remote, c.xff, got, c.want)
		}
	}
}
