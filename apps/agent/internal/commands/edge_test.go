package commands

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeCaddy struct {
	loaded      [][]byte
	err         error
	metricsText string
}

func (f *fakeCaddy) metrics(context.Context) ([]byte, error) {
	return []byte(f.metricsText), f.err
}

func (f *fakeCaddy) load(_ context.Context, cfg []byte) error {
	if f.err != nil {
		return f.err
	}
	f.loaded = append(f.loaded, cfg)
	return nil
}

func testEdgeConfig(dir string) EdgeConfig {
	return EdgeConfig{
		Dir: dir, AdminSocket: "/run/caddy/admin.sock", GID: 990,
		HTTPAddr: ":80", HTTPSAddr: ":443",
		PanelHost: "panel.example.net", PanelAPI: "127.0.0.1:8081", PanelWeb: "127.0.0.1:3000",
		MailHost: "mail.example.net",
	}
}

func newEdgeService(t *testing.T) (*Service, *fakeHost, *fakeCaddy) {
	t.Helper()
	h := &fakeHost{t: t, root: true}
	c := &fakeCaddy{}
	s := &Service{Edge: testEdgeConfig("/etc/caddy/orbiopanel"), host: h, caddy: c}
	return s, h, c
}

// selfSigned returns a PEM certificate for names, valid until notAfter, and its key.
func selfSigned(t *testing.T, notAfter time.Time, names ...string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    notAfter.Add(-90 * 24 * time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kder, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kder}))
}

func sampleHosts(t *testing.T) []*agentv1.EdgeHost {
	t.Helper()
	cert, key := selfSigned(t, time.Now().Add(60*24*time.Hour), "c.example.com")
	acme, none, up := agentv1.EdgeTls_EDGE_TLS_ACME, agentv1.EdgeTls_EDGE_TLS_NONE, agentv1.EdgeTls_EDGE_TLS_UPLOADED
	return []*agentv1.EdgeHost{
		{Name: "a.example.com", UpstreamPort: 30001, Tls: acme},
		{Name: "www.a.example.com", UpstreamPort: 30001, RedirectTo: "a.example.com", Tls: acme},
		{Name: "a2.example.com", UpstreamPort: 30001, Tls: acme},
		{Name: "b.example.com", UpstreamPort: 30002, Tls: none},
		{Name: "www.b.example.com", UpstreamPort: 30002, RedirectTo: "b.example.com", Tls: none},
		{Name: "c.example.com", UpstreamPort: 30003, Tls: up, CertPem: cert, KeyPem: key},
		{Name: "s.example.com", UpstreamPort: 30004, Suspended: true, Tls: acme},
	}
}

// route is the part of a Caddy route the tests look at.
type route struct {
	Match []struct {
		Host []string `json:"host"`
	} `json:"match"`
	Handle []map[string]any `json:"handle"`
}

type caddyDoc struct {
	Admin struct {
		Listen string `json:"listen"`
	} `json:"admin"`
	Apps struct {
		HTTP struct {
			HTTPPort  int `json:"http_port"`
			HTTPSPort int `json:"https_port"`
			Servers   map[string]struct {
				Listen         []string       `json:"listen"`
				Routes         []route        `json:"routes"`
				AutomaticHTTPS map[string]any `json:"automatic_https"`
			} `json:"servers"`
		} `json:"http"`
		TLS map[string]any `json:"tls"`
	} `json:"apps"`
}

// handlerFor finds the route matching host and returns its first handler.
func handlerFor(routes []route, host string) map[string]any {
	for _, r := range routes {
		for _, m := range r.Match {
			if slices.Contains(m.Host, host) {
				return r.Handle[0]
			}
		}
	}
	return nil
}

func TestApplyEdgeBuildsRoutes(t *testing.T) {
	s, h, c := newEdgeService(t)
	resp, err := s.ApplyEdge(context.Background(), &agentv1.ApplyEdgeRequest{Hosts: sampleHosts(t)})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetHosts() != 7 || !resp.GetChanged() {
		t.Fatalf("resp = %v", resp)
	}
	if len(c.loaded) != 1 || string(c.loaded[0]) != string(h.edge["caddy.json"]) {
		t.Fatal("the saved config is not the one Caddy loaded")
	}
	var doc caddyDoc
	if err := json.Unmarshal(c.loaded[0], &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Admin.Listen != "unix//run/caddy/admin.sock" {
		t.Errorf("admin listen = %q", doc.Admin.Listen)
	}
	https := doc.Apps.HTTP.Servers["edge_https"]
	plain := doc.Apps.HTTP.Servers["edge_http"]

	// Proxied hosts that share a container share one route.
	p := handlerFor(https.Routes, "a.example.com")
	if p["handler"] != "reverse_proxy" || handlerFor(https.Routes, "a2.example.com")["handler"] != "reverse_proxy" {
		t.Fatalf("a.example.com handler = %v", p)
	}
	ups, _ := json.Marshal(p["upstreams"])
	if string(ups) != `[{"dial":"127.0.0.1:30001"}]` {
		t.Errorf("upstreams = %s", ups)
	}
	// www redirects to the primary over HTTPS, keeping the path.
	r := handlerFor(https.Routes, "www.a.example.com")
	loc, _ := json.Marshal(r["headers"])
	if r["status_code"] != float64(301) || !strings.Contains(string(loc), `https://a.example.com{http.request.uri}`) {
		t.Errorf("www redirect = %v", r)
	}
	if handlerFor(https.Routes, "s.example.com")["status_code"] != float64(503) {
		t.Error("suspended host is not answered with 503")
	}
	// Served over HTTPS, so Caddy gets the mail server's certificate.
	if handlerFor(https.Routes, "mail.example.net")["status_code"] != float64(404) {
		t.Error("no route for the mail host")
	}
	if handlerFor(https.Routes, "panel.example.net")["handler"] != "subroute" {
		t.Error("no panel route")
	}
	// The file manager's large bodies get their own limit; everything else
	// keeps 1 MiB, and no path gets both.
	panel, _ := json.Marshal(handlerFor(https.Routes, "panel.example.net"))
	for _, want := range []string{`"max_size":1048576`, `"max_size":8388608`, `"not":[{"path_regexp"`} {
		if !strings.Contains(string(panel), want) {
			t.Errorf("panel route lacks %s: %s", want, panel)
		}
	}
	re := regexp.MustCompile(panelBigBodyPaths)
	for p, big := range map[string]bool{
		"/api/v1/accounts/0190f5a4-1c2b-7d3e-8f40-123456789abc/files/content":                                               true,
		"/api/v1/accounts/0190f5a4-1c2b-7d3e-8f40-123456789abc/files/uploads/0190f5a4-1c2b-7d3e-8f40-123456789abd":          true,
		"/api/v1/accounts/0190f5a4-1c2b-7d3e-8f40-123456789abc/files/uploads/0190f5a4-1c2b-7d3e-8f40-123456789abd/complete": false,
		"/api/v1/accounts/0190f5a4-1c2b-7d3e-8f40-123456789abc/files/folders":                                               false,
		"/api/v1/auth/login":               false,
		"/api/v1/accounts/x/files/content": false,
	} {
		if re.MatchString(p) != big {
			t.Errorf("%s: large body = %v", p, !big)
		}
	}
	// Hosts without a certificate are only on the HTTP server.
	if handlerFor(https.Routes, "b.example.com") != nil {
		t.Error("b.example.com (no TLS) is on the HTTPS server")
	}
	if handlerFor(plain.Routes, "b.example.com")["handler"] != "reverse_proxy" {
		t.Error("b.example.com is not proxied over HTTP")
	}
	rb := handlerFor(plain.Routes, "www.b.example.com")
	loc, _ = json.Marshal(rb["headers"])
	if !strings.Contains(string(loc), `http://b.example.com{http.request.uri}`) {
		t.Errorf("www.b redirect = %s", loc)
	}
	// Every HTTPS host (and the panel) is redirected from HTTP.
	for _, name := range []string{"a.example.com", "c.example.com", "s.example.com", "panel.example.net", "mail.example.net"} {
		if handlerFor(plain.Routes, name)["status_code"] != float64(308) {
			t.Errorf("%s is not redirected to HTTPS", name)
		}
	}
	// The uploaded certificate is on disk, loaded, and not managed by ACME.
	if !strings.HasPrefix(string(h.edge["certs/c.example.com.crt"]), "-----BEGIN CERTIFICATE-----") ||
		!strings.HasPrefix(string(h.edge["certs/c.example.com.key"]), "-----BEGIN PRIVATE KEY-----") {
		t.Error("uploaded certificate files missing")
	}
	skip, _ := json.Marshal(https.AutomaticHTTPS["skip_certificates"])
	if string(skip) != `["c.example.com"]` {
		t.Errorf("skip_certificates = %s", skip)
	}
	lf, _ := json.Marshal(doc.Apps.TLS["certificates"])
	if !strings.Contains(string(lf), "/etc/caddy/orbiopanel/certs/c.example.com.crt") {
		t.Errorf("load_files = %s", lf)
	}

	// The same request again changes nothing on disk.
	resp, err = s.ApplyEdge(context.Background(), &agentv1.ApplyEdgeRequest{Hosts: sampleHosts(t)[:5]})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := h.edge["certs/c.example.com.crt"]; ok {
		t.Error("certificate of a removed host was kept")
	}
	if !resp.GetChanged() {
		t.Error("removing hosts reported no change")
	}
}

func TestApplyEdgeWebmail(t *testing.T) {
	s, _, c := newEdgeService(t)
	s.Edge.Webmail = "127.0.0.1:8083"
	if err := s.Edge.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyEdge(context.Background(), &agentv1.ApplyEdgeRequest{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(c.loaded[0]), `"dial": "127.0.0.1:8083"`) || strings.Contains(string(c.loaded[0]), "for mail programs") {
		t.Errorf("webmail is not served: %s", c.loaded[0])
	}
}

func TestApplyEdgeSiteKeepsMailHost(t *testing.T) {
	s, _, c := newEdgeService(t)
	if _, err := s.ApplyEdge(context.Background(), &agentv1.ApplyEdgeRequest{Hosts: []*agentv1.EdgeHost{
		{Name: "mail.example.net", UpstreamPort: 30001, Tls: agentv1.EdgeTls_EDGE_TLS_ACME},
	}}); err != nil {
		t.Fatal(err)
	}
	var doc caddyDoc
	if err := json.Unmarshal(c.loaded[0], &doc); err != nil {
		t.Fatal(err)
	}
	if h := handlerFor(doc.Apps.HTTP.Servers["edge_https"].Routes, "mail.example.net"); h["handler"] != "reverse_proxy" {
		t.Errorf("handler = %v", h)
	}
	if n := strings.Count(string(c.loaded[0]), `"mail.example.net"`); n != 2 {
		t.Errorf("the name is in %d routes, want 2", n)
	}
}

func TestApplyEdgeIsDeterministic(t *testing.T) {
	s, _, c := newEdgeService(t)
	hosts := sampleHosts(t)[:5]
	for range 2 {
		if _, err := s.ApplyEdge(context.Background(), &agentv1.ApplyEdgeRequest{Hosts: hosts}); err != nil {
			t.Fatal(err)
		}
		slices.Reverse(hosts)
	}
	if string(c.loaded[0]) != string(c.loaded[1]) {
		t.Fatal("host order changed the config")
	}
}

func TestApplyEdgeRefuses(t *testing.T) {
	acme, up := agentv1.EdgeTls_EDGE_TLS_ACME, agentv1.EdgeTls_EDGE_TLS_UPLOADED
	good := func(name string) *agentv1.EdgeHost {
		return &agentv1.EdgeHost{Name: name, UpstreamPort: 30001, Tls: acme}
	}
	certA, keyA := selfSigned(t, time.Now().Add(time.Hour), "a.example.com")
	_, keyB := selfSigned(t, time.Now().Add(time.Hour), "a.example.com")
	expired, expiredKey := selfSigned(t, time.Now().Add(-time.Hour), "a.example.com")
	cases := map[string][]*agentv1.EdgeHost{
		"bad name":           {{Name: "a.example.com;evil", UpstreamPort: 30001, Tls: acme}},
		"wildcard":           {{Name: "*.example.com", UpstreamPort: 30001, Tls: acme}},
		"upper case":         {{Name: "A.example.com", UpstreamPort: 30001, Tls: acme}},
		"panel host":         {good("panel.example.net")},
		"duplicate":          {good("a.example.com"), good("a.example.com")},
		"no port":            {{Name: "a.example.com", Tls: acme}},
		"low port":           {{Name: "a.example.com", UpstreamPort: 22, Tls: acme}},
		"unspecified tls":    {{Name: "a.example.com", UpstreamPort: 30001}},
		"redirect missing":   {{Name: "a.example.com", RedirectTo: "b.example.com", Tls: acme}},
		"redirect self":      {{Name: "a.example.com", RedirectTo: "a.example.com", Tls: acme}},
		"redirect chain":     {good("c.example.com"), {Name: "a.example.com", RedirectTo: "b.example.com", Tls: acme}, {Name: "b.example.com", RedirectTo: "c.example.com", Tls: acme}},
		"cert without mode":  {{Name: "a.example.com", UpstreamPort: 30001, Tls: acme, CertPem: certA, KeyPem: keyA}},
		"uploaded no cert":   {{Name: "a.example.com", UpstreamPort: 30001, Tls: up}},
		"key mismatch":       {{Name: "a.example.com", UpstreamPort: 30001, Tls: up, CertPem: certA, KeyPem: keyB}},
		"cert for other":     {{Name: "b.example.com", UpstreamPort: 30001, Tls: up, CertPem: certA, KeyPem: keyA}},
		"cert expired":       {{Name: "a.example.com", UpstreamPort: 30001, Tls: up, CertPem: expired, KeyPem: expiredKey}},
		"cert junk":          {{Name: "a.example.com", UpstreamPort: 30001, Tls: up, CertPem: "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n", KeyPem: keyA}},
		"cert too large":     {{Name: "a.example.com", UpstreamPort: 30001, Tls: up, CertPem: certA + strings.Repeat("x", maxEdgeCertPEM), KeyPem: keyA}},
		"unknown tls number": {{Name: "a.example.com", UpstreamPort: 30001, Tls: agentv1.EdgeTls(9)}},
	}
	for name, hosts := range cases {
		t.Run(name, func(t *testing.T) {
			s, h, c := newEdgeService(t)
			_, err := s.ApplyEdge(context.Background(), &agentv1.ApplyEdgeRequest{Hosts: hosts})
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("err = %v", err)
			}
			if h.edgeCalls != 0 || len(c.loaded) != 0 {
				t.Fatal("something was written or loaded")
			}
		})
	}
}

func TestApplyEdgeKeepsSavedConfigWhenCaddyRefuses(t *testing.T) {
	s, h, c := newEdgeService(t)
	if _, err := s.ApplyEdge(context.Background(), &agentv1.ApplyEdgeRequest{Hosts: sampleHosts(t)[:1]}); err != nil {
		t.Fatal(err)
	}
	before := string(h.edge["caddy.json"])
	c.err = errors.New("caddy answered 400")
	_, err := s.ApplyEdge(context.Background(), &agentv1.ApplyEdgeRequest{Hosts: sampleHosts(t)})
	if status.Convert(err).Message() != "edge_unavailable" {
		t.Fatalf("err = %v", err)
	}
	if string(h.edge["caddy.json"]) != before {
		t.Fatal("saved config changed although Caddy refused it")
	}
}

func TestApplyEdgeOffOrNotRoot(t *testing.T) {
	s, h, _ := newEdgeService(t)
	h.root = false
	if _, err := s.ApplyEdge(context.Background(), &agentv1.ApplyEdgeRequest{}); status.Convert(err).Message() != "agent_not_root" {
		t.Fatalf("not root: %v", err)
	}
	s.Edge.Dir = ""
	if _, err := s.ApplyEdge(context.Background(), &agentv1.ApplyEdgeRequest{}); status.Convert(err).Message() != "edge_disabled" {
		t.Fatalf("disabled: %v", err)
	}
}

func TestBootstrapEdgeWritesOnlyWhenMissing(t *testing.T) {
	s, h, c := newEdgeService(t)
	if err := s.BootstrapEdge(func(string) bool { return true }); err != nil || h.edgeCalls != 0 {
		t.Fatalf("existing config replaced (err %v)", err)
	}
	if err := s.BootstrapEdge(func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	var doc caddyDoc
	if err := json.Unmarshal(h.edge["caddy.json"], &doc); err != nil {
		t.Fatal(err)
	}
	if handlerFor(doc.Apps.HTTP.Servers["edge_https"].Routes, "panel.example.net") == nil {
		t.Fatal("bootstrap config has no panel route")
	}
	if len(c.loaded) != 0 {
		t.Fatal("bootstrap loaded the config into Caddy")
	}
}

func TestEdgeIssuersAndPorts(t *testing.T) {
	s, _, c := newEdgeService(t)
	s.Edge.HTTPAddr, s.Edge.HTTPSAddr = "127.0.0.1:8480", "127.0.0.1:8443"
	s.Edge.ACMECA, s.Edge.ACMECARoot = "https://localhost:14000/dir", "/srv/pebble.pem"
	if _, err := s.ApplyEdge(context.Background(), &agentv1.ApplyEdgeRequest{Hosts: sampleHosts(t)[:2]}); err != nil {
		t.Fatal(err)
	}
	cfg := string(c.loaded[0])
	for _, want := range []string{
		`"https://{http.request.host}:8443{http.request.uri}"`,
		`"https://a.example.com:8443{http.request.uri}"`,
		`"ca": "https://localhost:14000/dir"`,
		`"trusted_roots_pem_files": [`,
		`"http_port": 8480`,
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config lacks %s", want)
		}
	}

	s.Edge.ACMECA, s.Edge.ACMEEmail = "", "ops@example.net"
	iss, _ := json.Marshal(s.issuers())
	if !strings.Contains(string(iss), "acme.zerossl.com") || !strings.Contains(string(iss), "ops@example.net") {
		t.Errorf("issuers = %s", iss)
	}
	s.Edge.ACMEEmail = ""
	if s.issuers() != nil {
		t.Error("issuers set without email or CA")
	}
}

func TestEdgeConfigValidate(t *testing.T) {
	ok := testEdgeConfig("/etc/caddy/orbiopanel")
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (EdgeConfig{}).Validate(); err != nil {
		t.Fatal("disabled edge refused:", err)
	}
	bad := map[string]func(*EdgeConfig){
		"relative dir":   func(c *EdgeConfig) { c.Dir = "caddy" },
		"root dir":       func(c *EdgeConfig) { c.Dir = "/" },
		"same ports":     func(c *EdgeConfig) { c.HTTPSAddr = ":80" },
		"bad port":       func(c *EdgeConfig) { c.HTTPAddr = ":http" },
		"bad panel":      func(c *EdgeConfig) { c.PanelHost = "panel" },
		"bad mail host":  func(c *EdgeConfig) { c.MailHost = "mail_host" },
		"bad webmail":    func(c *EdgeConfig) { c.Webmail = "localhost" },
		"only webmail":   func(c *EdgeConfig) { c.MailHost, c.Webmail = "", "127.0.0.1:8083" },
		"bad upstream":   func(c *EdgeConfig) { c.PanelAPI = "localhost" },
		"plain ACME CA":  func(c *EdgeConfig) { c.ACMECA = "http://ca.example" },
		"relative root":  func(c *EdgeConfig) { c.ACMECARoot = "pebble.pem" },
		"relative sock":  func(c *EdgeConfig) { c.AdminSocket = "admin.sock" },
		"relative logs":  func(c *EdgeConfig) { c.LogDir = "logs" },
		"unclean dir":    func(c *EdgeConfig) { c.Dir = "/etc/caddy/../x" },
		"https port bad": func(c *EdgeConfig) { c.HTTPSAddr = ":70000" },
	}
	for name, mut := range bad {
		c := ok
		mut(&c)
		if c.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestEdgeConfigDump writes a complete sample config (every kind of host,
// the panel route, access log and a custom CA) to ORBIO_TEST_EDGE_DUMP, so
// `caddy validate` can check it against the real Caddy (make test-edge-config).
func TestEdgeConfigDump(t *testing.T) {
	dir := os.Getenv("ORBIO_TEST_EDGE_DUMP")
	if dir == "" {
		t.Skip("set ORBIO_TEST_EDGE_DUMP to a directory")
	}
	s, h, _ := newEdgeService(t)
	s.Edge.Dir = dir
	s.Edge.AdminSocket = filepath.Join(dir, "admin.sock")
	s.Edge.LogDir = dir
	s.Edge.Webmail = "127.0.0.1:8083"
	s.Edge.ACMECA = "https://localhost:14000/dir"
	s.Edge.ACMECARoot = filepath.Join(dir, "ca.pem")
	ca, _ := selfSigned(t, time.Now().Add(time.Hour), "localhost")
	if err := os.WriteFile(s.Edge.ACMECARoot, []byte(ca), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyEdge(context.Background(), &agentv1.ApplyEdgeRequest{Hosts: sampleHosts(t)}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "certs"), 0o700); err != nil {
		t.Fatal(err)
	}
	for rel, b := range h.edge {
		if err := os.WriteFile(filepath.Join(dir, rel), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
