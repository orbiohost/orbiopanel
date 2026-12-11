package commands

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// EdgeConfig says how the agent drives Caddy, the public edge proxy. An
// empty Dir turns the edge off and ApplyEdge refuses.
type EdgeConfig struct {
	// Dir holds caddy.json (the complete config Caddy starts with) and
	// certs/ (uploaded certificates). Absolute; its parent must be root-owned.
	Dir string
	// AdminSocket is Caddy's admin API Unix socket.
	AdminSocket string
	// GID is the group Caddy runs as: it may read Dir, never write it.
	GID uint32
	// HTTPAddr and HTTPSAddr are Caddy's listen addresses (":80", ":443").
	HTTPAddr, HTTPSAddr string
	// PanelHost is the panel's own host name (empty: no panel route, as in
	// development). PanelAPI and PanelWeb are its upstreams.
	PanelHost, PanelAPI, PanelWeb string
	// MailHost is the mail server's public name (empty: none). Caddy serves a
	// short text there, so that it gets and renews the certificate, which
	// deploy/mail/sync-cert.sh copies for Postfix and Dovecot.
	MailHost string
	// Webmail is the webmail's address (127.0.0.1:port), served at MailHost
	// instead of the text. Empty: none.
	Webmail string
	// ACMEEmail is the ACME account contact. ACMECA, if set, replaces the
	// default CAs (Let's Encrypt, then ZeroSSL), e.g. Pebble in development;
	// ACMECARoot is a PEM file Caddy trusts for that CA's HTTPS.
	ACMEEmail, ACMECA, ACMECARoot string
	// LogDir, if set, receives the panel's access log (without cookies or tokens).
	LogDir string
}

// Limits on one ApplyEdge request.
const (
	maxEdgeHosts   = 10000
	maxEdgeCertPEM = 32 << 10
	maxEdgeKeyPEM  = 16 << 10
)

// Names of the files in EdgeConfig.Dir.
const (
	edgeConfigFile = "caddy.json"
	edgeCertDir    = "certs"
)

var (
	errEdgeDisabled    = status.Error(codes.FailedPrecondition, "edge_disabled")
	errEdgeUnavailable = status.Error(codes.FailedPrecondition, "edge_unavailable")
	errInvalidEdge     = status.Error(codes.InvalidArgument, "invalid_edge_request")
)

// caddyOps is what ApplyEdge asks of Caddy. Tests use a fake.
type caddyOps interface {
	// load replaces Caddy's running config; Caddy keeps the old one if it
	// refuses the new one.
	load(ctx context.Context, cfg []byte) error
	// metrics returns Caddy's Prometheus text metrics.
	metrics(ctx context.Context) ([]byte, error)
}

// edgeHost is a validated EdgeHost.
type edgeHost struct {
	Name       string
	Port       uint32
	RedirectTo string
	Suspended  bool
	TLS        agentv1.EdgeTls
	// Normalised PEM (re-encoded from the parsed DER) for EDGE_TLS_UPLOADED.
	CertPEM, KeyPEM []byte
}

func (h edgeHost) secure() bool { return h.TLS != agentv1.EdgeTls_EDGE_TLS_NONE }

// checkEdgeHosts validates a request against the agent's own rules. The
// API validates the same things; this is the second line of defence.
func (s *Service) checkEdgeHosts(in []*agentv1.EdgeHost, now time.Time) ([]edgeHost, error) {
	if len(in) > maxEdgeHosts {
		return nil, errInvalidEdge
	}
	out := make([]edgeHost, 0, len(in))
	byName := make(map[string]int, len(in))
	for _, h := range in {
		name := h.GetName()
		if !ValidHostname(name) || name == s.Edge.PanelHost {
			return nil, errInvalidEdge
		}
		if _, dup := byName[name]; dup {
			return nil, errInvalidEdge
		}
		e := edgeHost{Name: name, Port: h.GetUpstreamPort(), RedirectTo: h.GetRedirectTo(), Suspended: h.GetSuspended(), TLS: h.GetTls()}
		if e.RedirectTo == "" && (e.Port < 1024 || e.Port > 65535) {
			return nil, errInvalidEdge
		}
		switch e.TLS {
		case agentv1.EdgeTls_EDGE_TLS_NONE, agentv1.EdgeTls_EDGE_TLS_ACME:
			if h.GetCertPem() != "" || h.GetKeyPem() != "" {
				return nil, errInvalidEdge
			}
		case agentv1.EdgeTls_EDGE_TLS_UPLOADED:
			c, k, err := normaliseKeyPair(name, h.GetCertPem(), h.GetKeyPem(), now)
			if err != nil {
				return nil, errInvalidEdge
			}
			e.CertPEM, e.KeyPEM = c, k
		default:
			return nil, errInvalidEdge
		}
		byName[name] = len(out)
		out = append(out, e)
	}
	// A redirect must point at another host of the same request that is not
	// itself a redirect, so there are no loops or chains.
	for _, e := range out {
		if e.RedirectTo == "" {
			continue
		}
		i, ok := byName[e.RedirectTo]
		if !ok || e.RedirectTo == e.Name || out[i].RedirectTo != "" {
			return nil, errInvalidEdge
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// normaliseKeyPair checks an uploaded certificate (chain, leaf first) and
// key: they must match, the leaf must be valid for name and not expired.
// It returns both re-encoded from the parsed data, so nothing but the
// certificates and the key reaches disk.
func normaliseKeyPair(name, certPEM, keyPEM string, now time.Time) ([]byte, []byte, error) {
	if certPEM == "" || len(certPEM) > maxEdgeCertPEM || keyPEM == "" || len(keyPEM) > maxEdgeKeyPEM {
		return nil, nil, errors.New("size")
	}
	pair, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return nil, nil, err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, nil, err
	}
	if leaf.VerifyHostname(name) != nil || now.After(leaf.NotAfter) {
		return nil, nil, errors.New("not valid for this host")
	}
	var c bytes.Buffer
	for _, der := range pair.Certificate {
		if err := pem.Encode(&c, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
			return nil, nil, err
		}
	}
	der, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		return nil, nil, err
	}
	return c.Bytes(), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// portOf returns the port of a listen address such as ":443".
func portOf(addr string) (int, error) {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("invalid port in %q", addr)
	}
	return n, nil
}

// Validate checks the edge flags once at start-up.
func (c EdgeConfig) Validate() error {
	if c.Dir == "" {
		return nil
	}
	if !path.IsAbs(c.Dir) || path.Clean(c.Dir) != c.Dir || path.Dir(c.Dir) == c.Dir {
		return fmt.Errorf("edge dir %q must be an absolute directory below /", c.Dir)
	}
	if !path.IsAbs(c.AdminSocket) {
		return fmt.Errorf("caddy admin socket %q must be an absolute path", c.AdminSocket)
	}
	hp, err := portOf(c.HTTPAddr)
	if err != nil {
		return fmt.Errorf("edge HTTP address: %w", err)
	}
	sp, err := portOf(c.HTTPSAddr)
	if err != nil {
		return fmt.Errorf("edge HTTPS address: %w", err)
	}
	if hp == sp {
		return errors.New("edge HTTP and HTTPS ports must differ")
	}
	if c.PanelHost != "" {
		if !ValidHostname(c.PanelHost) {
			return fmt.Errorf("panel host %q is not a valid host name", c.PanelHost)
		}
		for _, u := range []string{c.PanelAPI, c.PanelWeb} {
			if _, err := portOf(u); err != nil {
				return fmt.Errorf("panel upstream: %w", err)
			}
		}
	}
	if c.MailHost != "" && !ValidHostname(c.MailHost) {
		return fmt.Errorf("mail host %q is not a valid host name", c.MailHost)
	}
	if c.Webmail != "" {
		if c.MailHost == "" {
			return errors.New("webmail needs the mail host name")
		}
		if _, err := portOf(c.Webmail); err != nil {
			return fmt.Errorf("webmail: %w", err)
		}
	}
	for _, p := range []string{c.ACMECARoot, c.LogDir} {
		if p != "" && !path.IsAbs(p) {
			return fmt.Errorf("%q must be an absolute path", p)
		}
	}
	if c.ACMECA != "" && !strings.HasPrefix(c.ACMECA, "https://") {
		return errors.New("ACME CA must be an https:// directory URL")
	}
	return nil
}

// Caddy JSON building blocks. Every value comes from validated fields.
type jsonObj = map[string]any

func matchHosts(hosts []string) []jsonObj { return []jsonObj{{"host": hosts}} }

func staticResponse(code int, headers map[string][]string, body string) jsonObj {
	h := jsonObj{"handler": "static_response", "status_code": code}
	if len(headers) > 0 {
		h["headers"] = headers
	}
	if body != "" {
		h["body"] = body
	}
	return h
}

const (
	suspendedBody = "This site is temporarily unavailable.\n"
	unknownBody   = "No site is configured for this address.\n"
	mailBody      = "This address is for mail programs.\n"
)

// renderEdge produces caddy.json and the certificate files (keyed by path
// relative to the edge dir). Output is deterministic for the same input.
func (s *Service) renderEdge(hosts []edgeHost) ([]byte, map[string][]byte, error) {
	c := s.Edge
	httpPort, err := portOf(c.HTTPAddr)
	if err != nil {
		return nil, nil, err
	}
	httpsPort, err := portOf(c.HTTPSAddr)
	if err != nil {
		return nil, nil, err
	}
	httpsSuffix, httpSuffix := "", ""
	if httpsPort != 443 {
		httpsSuffix = ":" + strconv.Itoa(httpsPort)
	}
	if httpPort != 80 {
		httpSuffix = ":" + strconv.Itoa(httpPort)
	}
	secure := map[string]bool{}
	for _, h := range hosts {
		secure[h.Name] = h.secure()
	}

	// One route per distinct handler, listing every host that uses it, so
	// the route list grows with accounts rather than with domains.
	type group struct {
		key     string
		hosts   []string
		handler jsonObj
	}
	build := func(hs []edgeHost) []jsonObj {
		groups := map[string]*group{}
		for _, h := range hs {
			var key string
			var handler jsonObj
			switch {
			case h.RedirectTo != "":
				scheme, suffix := "http://", httpSuffix
				if secure[h.RedirectTo] {
					scheme, suffix = "https://", httpsSuffix
				}
				key = "redirect " + h.RedirectTo
				handler = staticResponse(http.StatusMovedPermanently,
					map[string][]string{"Location": {scheme + h.RedirectTo + suffix + "{http.request.uri}"}}, "")
			case h.Suspended:
				key = "suspended"
				handler = staticResponse(http.StatusServiceUnavailable, map[string][]string{
					"Content-Type": {"text/plain; charset=utf-8"}, "Retry-After": {"3600"},
				}, suspendedBody)
			default:
				key = fmt.Sprintf("proxy %d", h.Port)
				handler = jsonObj{"handler": "reverse_proxy", "upstreams": []jsonObj{{"dial": fmt.Sprintf("127.0.0.1:%d", h.Port)}}}
			}
			g := groups[key]
			if g == nil {
				g = &group{key: key, handler: handler}
				groups[key] = g
			}
			g.hosts = append(g.hosts, h.Name)
		}
		keys := make([]string, 0, len(groups))
		for k := range groups {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		routes := make([]jsonObj, 0, len(keys))
		for _, k := range keys {
			g := groups[k]
			routes = append(routes, jsonObj{"match": matchHosts(g.hosts), "handle": []jsonObj{g.handler}, "terminal": true})
		}
		return routes
	}

	var tlsHosts, plainHosts []edgeHost
	var redirectToHTTPS []string
	var skip []string
	var loadFiles []jsonObj
	files := map[string][]byte{}
	for _, h := range hosts {
		if !h.secure() {
			plainHosts = append(plainHosts, h)
			continue
		}
		tlsHosts = append(tlsHosts, h)
		redirectToHTTPS = append(redirectToHTTPS, h.Name)
		if h.TLS == agentv1.EdgeTls_EDGE_TLS_UPLOADED {
			skip = append(skip, h.Name)
			certRel, keyRel := edgeCertDir+"/"+h.Name+".crt", edgeCertDir+"/"+h.Name+".key"
			files[certRel], files[keyRel] = h.CertPEM, h.KeyPEM
			loadFiles = append(loadFiles, jsonObj{
				"certificate": path.Join(c.Dir, certRel), "key": path.Join(c.Dir, keyRel), "tags": []string{"orbiopanel-uploaded"},
			})
		}
	}

	notFound := jsonObj{"handle": []jsonObj{staticResponse(http.StatusNotFound,
		map[string][]string{"Content-Type": {"text/plain; charset=utf-8"}}, unknownBody)}}

	httpsRoutes := []jsonObj{}
	httpsServer := jsonObj{"listen": []string{c.HTTPSAddr}}
	if c.PanelHost != "" {
		httpsRoutes = append(httpsRoutes, s.panelRoute())
		redirectToHTTPS = append(redirectToHTTPS, c.PanelHost)
		if c.LogDir != "" {
			httpsServer["logs"] = jsonObj{"logger_names": jsonObj{c.PanelHost: []string{"orbiopanel"}}, "skip_unmapped_hosts": true}
		}
	}
	// A site that had this name before the mail server did keeps it: refusing
	// it would stop every change to every site.
	_, taken := secure[c.MailHost]
	if c.MailHost != "" && c.MailHost != c.PanelHost && !taken {
		handle := []jsonObj{staticResponse(http.StatusNotFound,
			map[string][]string{"Content-Type": {"text/plain; charset=utf-8"}}, mailBody)}
		if c.Webmail != "" {
			handle = []jsonObj{
				{"handler": "headers", "response": jsonObj{"delete": []string{"Server", "X-Powered-By"}, "deferred": true}},
				{"handler": "request_body", "max_size": webmailBody},
				{"handler": "reverse_proxy", "upstreams": []jsonObj{{"dial": c.Webmail}}},
			}
		}
		httpsRoutes = append(httpsRoutes, jsonObj{"match": matchHosts([]string{c.MailHost}), "handle": handle, "terminal": true})
		redirectToHTTPS = append(redirectToHTTPS, c.MailHost)
	}
	httpsRoutes = append(httpsRoutes, build(tlsHosts)...)
	httpsRoutes = append(httpsRoutes, notFound)
	auto := jsonObj{"disable_redirects": true}
	if len(skip) > 0 {
		auto["skip_certificates"] = skip
	}
	httpsServer["routes"] = httpsRoutes
	httpsServer["automatic_https"] = auto

	httpRoutes := []jsonObj{}
	if len(redirectToHTTPS) > 0 {
		sort.Strings(redirectToHTTPS)
		httpRoutes = append(httpRoutes, jsonObj{
			"match": matchHosts(redirectToHTTPS),
			"handle": []jsonObj{staticResponse(http.StatusPermanentRedirect,
				map[string][]string{"Location": {"https://{http.request.host}" + httpsSuffix + "{http.request.uri}"}}, "")},
			"terminal": true,
		})
	}
	httpRoutes = append(httpRoutes, build(plainHosts)...)
	httpRoutes = append(httpRoutes, notFound)

	tlsApp := jsonObj{}
	if len(loadFiles) > 0 {
		tlsApp["certificates"] = jsonObj{"load_files": loadFiles}
	}
	if iss := s.issuers(); iss != nil {
		tlsApp["automation"] = jsonObj{"policies": []jsonObj{{"issuers": iss}}}
	}

	apps := jsonObj{
		"http": jsonObj{
			// Per-host request and byte counters for site stats (P1-D13),
			// read by EdgeTraffic through the admin socket. Nothing is
			// logged per request.
			"metrics":    jsonObj{"per_host": true},
			"http_port":  httpPort,
			"https_port": httpsPort,
			"servers": jsonObj{
				"edge_https": httpsServer,
				"edge_http":  jsonObj{"listen": []string{c.HTTPAddr}, "routes": httpRoutes, "automatic_https": jsonObj{"disable_redirects": true}},
			},
		},
	}
	if len(tlsApp) > 0 {
		apps["tls"] = tlsApp
	}
	cfg := jsonObj{
		"admin": jsonObj{"listen": "unix/" + c.AdminSocket, "config": jsonObj{"persist": false}},
		"apps":  apps,
	}
	if c.PanelHost != "" && c.LogDir != "" {
		cfg["logging"] = jsonObj{"logs": jsonObj{
			"default": jsonObj{"exclude": []string{"http.log.access.orbiopanel"}},
			"orbiopanel": jsonObj{
				"writer": jsonObj{"output": "file", "filename": path.Join(c.LogDir, "orbiopanel.log"), "roll_size_mb": 50, "roll_keep": 10},
				// Never log cookies or tokens.
				"encoder": jsonObj{"format": "filter", "wrap": jsonObj{"format": "json"}, "fields": jsonObj{
					"request>headers>Cookie":        jsonObj{"filter": "delete"},
					"request>headers>X-Csrf-Token":  jsonObj{"filter": "delete"},
					"request>headers>Authorization": jsonObj{"filter": "delete"},
					"resp_headers>Set-Cookie":       jsonObj{"filter": "delete"},
				}},
				"include": []string{"http.log.access.orbiopanel"},
			},
		}}
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return append(b, '\n'), files, nil
}

// Panel request body limits.
const (
	panelBody         = 1 << 20
	panelBigBody      = 8 << 20
	webmailBody       = 41 << 20 // post_max_size in deploy/webmail/php.ini, and a little
	panelBigBodyPaths = `^/api/v1/accounts/[0-9a-f-]{36}/files/(content|uploads/[0-9a-f-]{36})$`
)

// panelRoute serves the panel: the API and job WebSockets to the API, the
// rest to the web app. The apps set their own security headers.
func (s *Service) panelRoute() jsonObj {
	c := s.Edge
	proxy := func(dial string) jsonObj {
		return jsonObj{"handler": "reverse_proxy", "upstreams": []jsonObj{{"dial": dial}}}
	}
	// Request bodies: 1 MiB, except the file manager's whole-file saves and
	// upload chunks (the API caps those at 8 MiB and 4 MiB itself).
	bigBody := jsonObj{"path_regexp": jsonObj{"name": "files_body", "pattern": panelBigBodyPaths}}
	return jsonObj{
		"match": matchHosts([]string{c.PanelHost}),
		"handle": []jsonObj{{"handler": "subroute", "routes": []jsonObj{
			{"handle": []jsonObj{
				{"handler": "headers", "response": jsonObj{"delete": []string{"Server", "X-Powered-By"}, "deferred": true}},
				{"handler": "encode", "encodings": jsonObj{"zstd": jsonObj{}, "gzip": jsonObj{}}, "prefer": []string{"zstd", "gzip"}},
			}},
			{"match": []jsonObj{bigBody}, "handle": []jsonObj{{"handler": "request_body", "max_size": panelBigBody}}},
			{"match": []jsonObj{{"not": []jsonObj{bigBody}}}, "handle": []jsonObj{{"handler": "request_body", "max_size": panelBody}}},
			{"match": []jsonObj{{"path": []string{"/api/*", "/ws/*"}}}, "handle": []jsonObj{proxy(c.PanelAPI)}, "terminal": true},
			{"handle": []jsonObj{proxy(c.PanelWeb)}},
		}}},
		"terminal": true,
	}
}

// issuers returns the ACME issuers, or nil for Caddy's defaults.
func (s *Service) issuers() []jsonObj {
	c := s.Edge
	acme := func(ca string) jsonObj {
		o := jsonObj{"module": "acme"}
		if ca != "" {
			o["ca"] = ca
		}
		if c.ACMEEmail != "" {
			o["email"] = c.ACMEEmail
		}
		if c.ACMECA != "" && c.ACMECARoot != "" {
			o["trusted_roots_pem_files"] = []string{c.ACMECARoot}
		}
		return o
	}
	switch {
	case c.ACMECA != "":
		return []jsonObj{acme(c.ACMECA)}
	case c.ACMEEmail != "":
		// Let's Encrypt first, ZeroSSL if it fails (Caddy gets ZeroSSL's
		// account binding from the email).
		return []jsonObj{acme(""), acme("https://acme.zerossl.com/v2/DV90")}
	}
	return nil
}

// ApplyEdge replaces every site route on the edge.
func (s *Service) ApplyEdge(ctx context.Context, req *agentv1.ApplyEdgeRequest) (*agentv1.ApplyEdgeResponse, error) {
	if s.Edge.Dir == "" || s.caddy == nil {
		return nil, errEdgeDisabled
	}
	if !s.host.isRoot() {
		return nil, errNotRoot
	}
	hosts, err := s.checkEdgeHosts(req.GetHosts(), time.Now())
	if err != nil {
		return nil, err
	}
	cfg, certs, err := s.renderEdge(hosts)
	if err != nil {
		return nil, status.Error(codes.Internal, "render edge config")
	}
	s.edgeMu.Lock()
	defer s.edgeMu.Unlock()

	// Certificates first: the config Caddy loads refers to them.
	if _, err := s.host.writeEdge(s.Edge.Dir, s.Edge.GID, certs, false); err != nil {
		return nil, edgeWriteFailure(err)
	}
	if err := s.caddy.load(ctx, cfg); err != nil {
		slog.Warn("agent.edge.load_failed", "err", err)
		return nil, errEdgeUnavailable
	}
	// Caddy runs the new config; save it for the next start and drop
	// certificates that are no longer used.
	all := make(map[string][]byte, len(certs)+1)
	for k, v := range certs {
		all[k] = v
	}
	all[edgeConfigFile] = cfg
	changed, err := s.host.writeEdge(s.Edge.Dir, s.Edge.GID, all, true)
	if err != nil {
		return nil, edgeWriteFailure(err)
	}
	return &agentv1.ApplyEdgeResponse{Hosts: uint32(len(hosts)), Changed: changed}, nil //nolint:gosec // at most maxEdgeHosts
}

// BootstrapEdge writes a config with no sites if the edge dir has none yet,
// so Caddy can start on a new server (with the panel route, if any). It
// never replaces an existing config.
func (s *Service) BootstrapEdge(exists func(string) bool) error {
	if s.Edge.Dir == "" || exists(path.Join(s.Edge.Dir, edgeConfigFile)) {
		return nil
	}
	cfg, _, err := s.renderEdge(nil)
	if err != nil {
		return err
	}
	_, err = s.host.writeEdge(s.Edge.Dir, s.Edge.GID, map[string][]byte{edgeConfigFile: cfg}, false)
	return err
}

func edgeWriteFailure(err error) error {
	if errors.Is(err, errRootUnsafe) {
		return errRootUnsafe
	}
	return status.Error(codes.Internal, "write edge config")
}

// caddyAdmin talks to Caddy's admin API over its Unix socket.
type caddyAdmin struct{ c *http.Client }

// NewCaddyAdmin returns a client for the admin socket.
func NewCaddyAdmin(socket string) caddyOps {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		DisableKeepAlives: true,
	}
	return caddyAdmin{c: &http.Client{Transport: tr, Timeout: time.Minute}}
}

// maxCaddyMetrics caps the metrics answer read from Caddy.
const maxCaddyMetrics = 16 << 20

func (a caddyAdmin) metrics(ctx context.Context) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/metrics", nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("caddy answered %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxCaddyMetrics+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxCaddyMetrics {
		return nil, errors.New("caddy metrics too large")
	}
	return b, nil
}

func (a caddyAdmin) load(ctx context.Context, cfg []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/load", bytes.NewReader(cfg))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("caddy answered %s: %s", resp.Status, bytes.TrimSpace(msg))
	}
	return nil
}
