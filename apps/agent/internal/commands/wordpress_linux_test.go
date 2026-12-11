//go:build linux

package commands

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc/status"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// isCode reports whether err is an RPC error with message code.
func isCode(err error, code string) bool {
	st, ok := status.FromError(err)
	return err != nil && ok && st.Message() == code
}

// TestLinuxWordPress installs WordPress in a real account container and
// drives the toolkit against it. It downloads WordPress and LiteSpeed Cache
// from wordpress.org, so it runs only with ORBIO_TEST_WORDPRESS=1, plus
// ORBIO_TEST_OLS_IMAGE and ORBIO_TEST_MARIADB_SOCKET.
func TestLinuxWordPress(t *testing.T) {
	image, sock := os.Getenv("ORBIO_TEST_OLS_IMAGE"), os.Getenv("ORBIO_TEST_MARIADB_SOCKET")
	if os.Getenv("ORBIO_TEST_WORDPRESS") != "1" || image == "" || sock == "" {
		t.Skip("set ORBIO_TEST_WORDPRESS=1, ORBIO_TEST_OLS_IMAGE and ORBIO_TEST_MARIADB_SOCKET (needs internet)")
	}
	base := needRoot(t)
	// The account's user must be able to reach its home.
	must(t, os.Chmod(filepath.Dir(base), 0o711))
	must(t, os.Chmod(base, 0o711))
	docker, err := NewDocker("")
	must(t, err)
	defer docker.Close()
	acc := AccountConfig{Root: filepath.Join(base, "accounts"), UIDMin: 59900, UIDMax: 59999}
	rt := RuntimeConfig{Root: filepath.Join(base, "runtime"), Image: image, PHPVersions: []string{"8.3", "8.4", "8.5", "8.6"}}
	s := New(acc, rt, EdgeConfig{}, FilesConfig{}, docker)
	m, err := NewMariaDB(sock)
	must(t, err)
	defer m.Close()
	s.UseDatabases(DatabasesConfig{Socket: sock}, m)

	ctx := context.Background()
	const uid, port = 59978, 39978
	account := ref("zwtest", uid)
	_, err = s.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: meta(), Account: account})
	must(t, err)
	purge := func() {
		_, _ = s.PurgeDatabases(context.Background(), &agentv1.PurgeDatabasesRequest{Meta: meta(), Account: account})
	}
	purge()
	t.Cleanup(func() {
		purge()
		_, _ = s.RemoveAccountRuntime(context.Background(), &agentv1.RemoveAccountRuntimeRequest{Meta: meta(), Account: account})
		_, _ = s.DeleteAccount(context.Background(), &agentv1.DeleteAccountRequest{Meta: meta(), Account: account})
	})
	_, err = s.EnsureAccountRuntime(ctx, &agentv1.EnsureAccountRuntimeRequest{Meta: meta(), Account: account, HostPort: port, Vhosts: []*agentv1.Vhost{
		{Id: siteA, Domains: []string{"wp.zwtest.test"}, DocRoot: "sites/wp/public", PhpVersion: "8.4"},
		{Id: siteB, Domains: []string{"bad.zwtest.test"}, DocRoot: "sites/bad/public", PhpVersion: "8.4"},
	}})
	must(t, err)
	home := filepath.Join(acc.Root, "zwtest")

	_, err = s.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: meta(), Account: account, Name: "wp"})
	must(t, err)
	u, err := s.CreateDbUser(ctx, &agentv1.CreateDbUserRequest{Meta: meta(), Account: account, Name: "wp"})
	must(t, err)
	_, err = s.SetDbAccess(ctx, &agentv1.SetDbAccessRequest{Meta: meta(), Account: account, User: "wp", Database: "wp", Access: agentv1.DbAccess_DB_ACCESS_ALL})
	must(t, err)

	site := &agentv1.WpSite{DocRoot: "sites/wp/public", PhpVersion: "8.4", SiteId: siteA}
	install := func(site *agentv1.WpSite, host, dbPass string) (*agentv1.WpInstallResponse, error) {
		return s.WpInstall(ctx, &agentv1.WpInstallRequest{
			Meta: meta(), Account: account, Site: site, Url: "http://" + host, Title: "Orbio WP Test",
			AdminUser: "admin", AdminEmail: "admin@example.com", AdminPassword: "Adm1nPassw0rdForTests42",
			DbName: "zwtest_wp", DbUser: "zwtest_wp", DbPassword: dbPass,
		})
	}

	// A failing install (wrong database password) leaves the document root
	// as it was, and its message never carries a secret.
	badSite := &agentv1.WpSite{DocRoot: "sites/bad/public", PhpVersion: "8.4", SiteId: siteB}
	wrong := strings.Repeat("A", 26)
	r, err := install(badSite, "bad.zwtest.test", wrong)
	must(t, err)
	if r.GetOk() || r.GetFailedStep() != "config" || strings.Contains(r.GetError(), wrong) || strings.Contains(r.GetError(), "Adm1n") {
		t.Fatalf("install with a wrong db password = %v", r)
	}
	ents, _ := os.ReadDir(filepath.Join(home, "sites/bad/public"))
	if len(ents) != 1 || ents[0].Name() != "index.html" {
		t.Fatalf("after a failed install the document root holds %v", ents)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "sites/bad/public/index.html")); !bytes.Equal(b, starterIndex) {
		t.Fatal("starter page not restored")
	}

	start := time.Now()
	r, err = install(site, "wp.zwtest.test", u.GetPassword())
	must(t, err)
	if !r.GetOk() {
		t.Fatalf("install = %v", r)
	}
	t.Logf("install took %s, WordPress %s", time.Since(start).Round(time.Second), r.GetState().GetVersion())
	st := r.GetState()
	if st.GetVersion() == "" || !st.GetLscacheActive() || !st.GetLscacheEnabled() {
		t.Fatalf("state after install = %v", st)
	}
	// Files belong to the account, not root.
	fi, err := os.Stat(filepath.Join(home, "sites/wp/public/wp-config.php"))
	must(t, err)
	if fi.Sys().(*syscall.Stat_t).Uid != uid {
		t.Fatalf("wp-config.php owner = %d", fi.Sys().(*syscall.Stat_t).Uid)
	}
	if _, err := os.Stat(filepath.Join(home, "sites/wp/public/index.html")); !os.IsNotExist(err) {
		t.Fatal("starter page still there")
	}

	// Installing again is refused: the document root is not empty.
	if _, err := install(site, "wp.zwtest.test", u.GetPassword()); !isCode(err, "wp_docroot_not_empty") {
		t.Fatalf("second install: %v", err)
	}

	get := func() (int, string, http.Header) {
		t.Helper()
		var lastErr error
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
			req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
			req.Host = "wp.zwtest.test"
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				lastErr = err
				continue
			}
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			_ = resp.Body.Close()
			return resp.StatusCode, string(b), resp.Header
		}
		t.Fatalf("site unreachable: %v", lastErr)
		return 0, "", nil
	}
	code, body, _ := get()
	if code != http.StatusOK || !strings.Contains(body, "Orbio WP Test") {
		t.Fatalf("home page: %d %.200q", code, body)
	}
	// LiteSpeed Cache works with the server: the second request is a hit,
	// stored in the site's own cache directory in the home.
	_, _, h := get()
	if got := strings.ToLower(h.Get("X-LiteSpeed-Cache")); got != "hit" {
		t.Fatalf("X-LiteSpeed-Cache = %q, want hit", got)
	}
	cacheDir := filepath.Join(home, lscacheDir, vhostName(siteA))
	if _, err := os.Stat(cacheDir); err != nil {
		t.Fatalf("cache directory: %v", err)
	}

	cache := func(a agentv1.WpCacheAction) *agentv1.WpLsCacheResponse {
		t.Helper()
		r, err := s.WpLsCache(ctx, &agentv1.WpLsCacheRequest{Meta: meta(), Account: account, Site: site, Action: a})
		must(t, err)
		if !r.GetOk() {
			t.Fatalf("lscache %v = %v", a, r)
		}
		return r
	}
	if r := cache(agentv1.WpCacheAction_WP_CACHE_ACTION_PURGE); !r.GetLscacheEnabled() {
		t.Fatal("purge turned the cache off")
	}
	if _, _, h := get(); strings.ToLower(h.Get("X-LiteSpeed-Cache")) == "hit" {
		t.Fatal("still a cache hit after purge")
	}
	if r := cache(agentv1.WpCacheAction_WP_CACHE_ACTION_DISABLE); r.GetLscacheEnabled() {
		t.Fatal("disable left it enabled")
	}
	l, err := s.WpList(ctx, &agentv1.WpListRequest{Meta: meta(), Account: account, Site: site})
	must(t, err)
	if !l.GetOk() || l.GetState().GetLscacheEnabled() || !l.GetState().GetLscacheActive() {
		t.Fatalf("list after disable = %v", l)
	}
	get()
	if _, _, h := get(); strings.ToLower(h.Get("X-LiteSpeed-Cache")) == "hit" {
		t.Fatal("cache hit with the cache off")
	}
	if r := cache(agentv1.WpCacheAction_WP_CACHE_ACTION_ENABLE); !r.GetLscacheEnabled() {
		t.Fatal("enable left it disabled")
	}

	// Updates: a typed list of slugs; anything that could be an option is refused.
	_, err = s.WpUpdate(ctx, &agentv1.WpUpdateRequest{Meta: meta(), Account: account, Site: site, Plugins: []string{"--require=/tmp/x.php"}})
	if !isCode(err, "invalid_wp_request") {
		t.Fatalf("option as slug: %v", err)
	}
	up, err := s.WpUpdate(ctx, &agentv1.WpUpdateRequest{Meta: meta(), Account: account, Site: site, Core: true, Plugins: []string{"akismet", lscacheSlug}})
	must(t, err)
	if !up.GetOk() || up.GetState().GetVersion() == "" {
		t.Fatalf("update = %v", up)
	}
	names := func(cs []*agentv1.WpComponent) (out []string) {
		for _, c := range cs {
			out = append(out, c.GetName())
		}
		return out
	}
	if !slices.Contains(names(up.GetState().GetPlugins()), lscacheSlug) || len(up.GetState().GetThemes()) == 0 {
		t.Fatalf("state after update = %v", up.GetState())
	}

	// A site without WordPress says so.
	_, err = s.WpList(ctx, &agentv1.WpListRequest{Meta: meta(), Account: account, Site: badSite})
	if !isCode(err, "wp_not_installed") {
		t.Fatalf("list of an empty site: %v", err)
	}
}
