//go:build linux

package commands

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

func TestLinuxWriteRuntimeOwnershipAndStaleFiles(t *testing.T) {
	root := needRoot(t)
	h := linuxHost{}
	files := map[string][]byte{
		"passwd": []byte("p\n"), "group": []byte("g\n"),
		"ols/httpd_config.conf": []byte("c\n"), "ols/php-workers": nil,
		"ols/vhosts/sa.conf": []byte("a\n"), "ols/vhosts/sb.conf": []byte("b\n"),
	}
	if err := h.writeRuntime(root, "shop", 20011, files); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"shop", "shop/ols", "shop/ols/vhosts"} {
		fi, err := os.Lstat(filepath.Join(root, d))
		if err != nil {
			t.Fatal(err)
		}
		if uid, gid := ownerOf(fi); !fi.IsDir() || fi.Mode().Perm() != 0o750 || uid != 0 || gid != 20011 {
			t.Fatalf("%s: mode %v owner %d:%d", d, fi.Mode(), uid, gid)
		}
	}
	fi, err := os.Lstat(filepath.Join(root, "shop/ols/vhosts/sa.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if uid, gid := ownerOf(fi); fi.Mode().Perm() != 0o640 || uid != 0 || gid != 20011 {
		t.Fatalf("file mode %v owner %d:%d", fi.Mode(), uid, gid)
	}

	delete(files, "ols/vhosts/sb.conf")
	files["ols/vhosts/sa.conf"] = []byte("a2\n")
	if err := h.writeRuntime(root, "shop", 20011, files); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "shop/ols/vhosts/sb.conf")); !os.IsNotExist(err) {
		t.Fatal("stale vhost file was kept")
	}
	if b, _ := os.ReadFile(filepath.Join(root, "shop/ols/vhosts/sa.conf")); string(b) != "a2\n" {
		t.Fatalf("sa.conf = %q", b)
	}
	if ok, err := h.removeRuntime(root, "shop"); !ok || err != nil {
		t.Fatalf("remove = %v, %v", ok, err)
	}
}

func TestLinuxWriteRuntimeRefusesSymlink(t *testing.T) {
	root := needRoot(t)
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(root, "shop")); err != nil {
		t.Fatal(err)
	}
	if err := (linuxHost{}).writeRuntime(root, "shop", 20011, map[string][]byte{"passwd": []byte("x")}); err == nil {
		t.Fatal("writeRuntime followed a symlink")
	}
	if _, err := os.Lstat(filepath.Join(target, "passwd")); !os.IsNotExist(err) {
		t.Fatal("a file was written through the symlink")
	}
}

// TestLinuxRuntimeServesSites runs a real account container. It needs root,
// Docker and the site image: ORBIO_TEST_OLS_IMAGE=orbiopanel/ols:dev
// (make images builds it). It creates and removes a real Linux user.
func TestLinuxRuntimeServesSites(t *testing.T) {
	image := os.Getenv("ORBIO_TEST_OLS_IMAGE")
	if image == "" {
		t.Skip("set ORBIO_TEST_OLS_IMAGE to run account containers")
	}
	needRoot(t)
	base := t.TempDir()
	if err := os.Chmod(base, 0o711); err != nil {
		t.Fatal(err)
	}
	docker, err := NewDocker("")
	if err != nil {
		t.Fatal(err)
	}
	defer docker.Close()
	acc := AccountConfig{Root: filepath.Join(base, "accounts"), UIDMin: 59900, UIDMax: 59999}
	rt := RuntimeConfig{Root: filepath.Join(base, "runtime"), Image: image, PHPVersions: []string{"8.3", "8.4", "8.5", "8.6"}}
	s := New(acc, rt, EdgeConfig{}, FilesConfig{}, docker)
	// With ORBIO_TEST_MARIADB_SOCKET too, PHP must reach its own database
	// through the socket mounted into the container.
	if sock := os.Getenv("ORBIO_TEST_MARIADB_SOCKET"); sock != "" {
		m, err := NewMariaDB(sock)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		s.UseDatabases(DatabasesConfig{Socket: sock}, m)
	}
	ctx := context.Background()
	account := ref("zrtest", 59977)
	const port = 39977

	if _, err := s.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: meta(), Account: account}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.RemoveAccountRuntime(context.Background(), &agentv1.RemoveAccountRuntimeRequest{Meta: meta(), Account: account})
		_, _ = s.DeleteAccount(context.Background(), &agentv1.DeleteAccountRequest{Meta: meta(), Account: account})
	})

	home := filepath.Join(acc.Root, "zrtest")
	put := func(rel, content string) {
		t.Helper()
		p := filepath.Join(home, rel)
		for d := filepath.Dir(p); d != home; d = filepath.Dir(d) {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chown(d, 59977, 59977); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(p, 59977, 59977); err != nil {
			t.Fatal(err)
		}
	}
	put("sites/php/public/index.php", `<?php echo "uid=", posix_getuid(), " php=", PHP_MAJOR_VERSION, ".", PHP_MINOR_VERSION;`)
	put("sites/static/index.html", "static ok")
	put("sites/static/secret.php", "<?php // SOURCE-MUST-NOT-LEAK")
	put("sites/php/public/ip.php", `<?php echo $_SERVER["REMOTE_ADDR"];`)
	if s.db != nil {
		purge := func() {
			_, _ = s.PurgeDatabases(context.Background(), &agentv1.PurgeDatabasesRequest{Meta: meta(), Account: account})
		}
		purge() // what an interrupted run left behind
		t.Cleanup(purge)
		_, err := s.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: meta(), Account: account, Name: "app"})
		must(t, err)
		u, err := s.CreateDbUser(ctx, &agentv1.CreateDbUserRequest{Meta: meta(), Account: account, Name: "app"})
		must(t, err)
		_, err = s.SetDbAccess(ctx, &agentv1.SetDbAccessRequest{Meta: meta(), Account: account, User: "app", Database: "app", Access: agentv1.DbAccess_DB_ACCESS_ALL})
		must(t, err)
		// "localhost" is PHP's default socket, /run/mysqld/mysqld.sock.
		put("sites/php/public/db.php", fmt.Sprintf(`<?php $m = new mysqli("localhost", "zrtest_app", %q, "zrtest_app");
echo $m->query("SELECT 40 + 2")->fetch_row()[0];`, u.GetPassword()))
	}
	if err := os.Chown(home, 59977, 59977); err != nil {
		t.Fatal(err)
	}

	req := &agentv1.EnsureAccountRuntimeRequest{Meta: meta(), Account: account, HostPort: port, Vhosts: []*agentv1.Vhost{
		{Id: siteA, Domains: []string{"php.zrtest.test"}, DocRoot: "sites/php/public", PhpVersion: "8.5"},
		{Id: siteB, Domains: []string{"static.zrtest.test"}, DocRoot: "sites/static"},
	}}
	r, err := s.EnsureAccountRuntime(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if !r.GetRecreated() || r.GetState() != "running" {
		t.Fatalf("ensure = %v", r)
	}

	get := func(host, path string) (int, string, error) {
		hreq, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
		hreq.Host = host
		resp, err := http.DefaultClient.Do(hreq)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return resp.StatusCode, string(b), nil
	}
	var code int
	var body string
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		if code, body, err = get("php.zrtest.test", "/"); err == nil && code == http.StatusOK {
			break
		}
	}
	if code != http.StatusOK || body != "uid=59977 php=8.5" {
		t.Fatalf("php site: %d %q %v", code, body, err)
	}
	if s.db != nil {
		if code, body, _ = get("php.zrtest.test", "/db.php"); code != http.StatusOK || body != "42" {
			t.Fatalf("PHP to MariaDB through the socket: %d %q", code, body)
		}
	}
	// The client address PHP sees comes from X-Forwarded-For, which Caddy
	// sets (P1-C23).
	ipReq, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/ip.php", port), nil)
	ipReq.Host = "php.zrtest.test"
	ipReq.Header.Set("X-Forwarded-For", "203.0.113.9")
	if resp, err := http.DefaultClient.Do(ipReq); err != nil {
		t.Fatal(err)
	} else {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		_ = resp.Body.Close()
		if string(b) != "203.0.113.9" {
			t.Fatalf("client address seen by PHP = %q, want the forwarded one", b)
		}
	}
	if code, body, _ = get("static.zrtest.test", "/"); code != http.StatusOK || body != "static ok" {
		t.Fatalf("static site: %d %q", code, body)
	}
	if code, body, _ = get("static.zrtest.test", "/secret.php"); code == http.StatusOK || strings.Contains(body, "SOURCE-MUST-NOT-LEAK") {
		t.Fatalf("static site served PHP source: %d %q", code, body)
	}
	if code, _, _ = get("unknown.zrtest.test", "/"); code != http.StatusNotFound {
		t.Fatalf("unknown host: %d, want 404", code)
	}

	// Same request again: nothing changes.
	if r, err = s.EnsureAccountRuntime(ctx, req); err != nil || r.GetRecreated() {
		t.Fatalf("second ensure = %v, %v", r, err)
	}
	// Suspended: the container stops and the port closes.
	req.Suspended = true
	if r, err = s.EnsureAccountRuntime(ctx, req); err != nil || r.GetState() != "exited" {
		t.Fatalf("suspend = %v, %v", r, err)
	}
	if _, _, err = get("php.zrtest.test", "/"); err == nil {
		t.Fatal("suspended account still answers")
	}
}

// TestLinuxContainersCannotReachEachOther runs two account containers and
// probes from one PHP site: the other container (its own network, with
// inter-container traffic off) and both host ports (published on the
// host's loopback only) must be closed, while the probe's own web server
// is open, which shows the probe works. Needs what TestLinuxRuntimeServesSites needs.
func TestLinuxContainersCannotReachEachOther(t *testing.T) {
	image := os.Getenv("ORBIO_TEST_OLS_IMAGE")
	if image == "" {
		t.Skip("set ORBIO_TEST_OLS_IMAGE to run account containers")
	}
	needRoot(t)
	base := t.TempDir()
	if err := os.Chmod(base, 0o711); err != nil {
		t.Fatal(err)
	}
	docker, err := NewDocker("")
	if err != nil {
		t.Fatal(err)
	}
	defer docker.Close()
	acc := AccountConfig{Root: filepath.Join(base, "accounts"), UIDMin: 59900, UIDMax: 59999}
	rt := RuntimeConfig{Root: filepath.Join(base, "runtime"), Image: image, PHPVersions: []string{"8.3", "8.4", "8.5", "8.6"}}
	ctx := context.Background()
	// Docker Desktop runs containers in its own VM with its own networking
	// (it also adds host.docker.internal), so this proves nothing about the
	// Docker Engine that production uses. CI runs it on Docker Engine.
	if info, err := docker.c.Info(ctx, client.InfoOptions{}); err == nil && info.Info.OperatingSystem == "Docker Desktop" {
		t.Skip("Docker Desktop networking differs from Docker Engine; this test runs in CI on Docker Engine")
	}
	s := New(acc, rt, EdgeConfig{}, FilesConfig{}, docker)

	start := func(name string, uid, port uint32, probe string) {
		t.Helper()
		account := ref(name, uid)
		if _, err := s.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: meta(), Account: account}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = s.RemoveAccountRuntime(context.Background(), &agentv1.RemoveAccountRuntimeRequest{Meta: meta(), Account: account})
			_, _ = s.DeleteAccount(context.Background(), &agentv1.DeleteAccountRequest{Meta: meta(), Account: account})
		})
		dir := filepath.Join(acc.Root, name, "web")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "index.php"), []byte(probe), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{dir, filepath.Join(dir, "index.php")} {
			if err := os.Chown(p, int(uid), int(uid)); err != nil {
				t.Fatal(err)
			}
		}
		_, err := s.EnsureAccountRuntime(ctx, &agentv1.EnsureAccountRuntimeRequest{Meta: meta(), Account: account, HostPort: port, Vhosts: []*agentv1.Vhost{
			{Id: siteA, Domains: []string{name + ".test"}, DocRoot: "web", PhpVersion: "8.4"},
		}})
		if err != nil {
			t.Fatal(err)
		}
	}
	// Each target is host:port; the answer is "host:port=open|closed ...".
	const probe = `<?php $out = [];
foreach (explode(",", $_GET["t"] ?? "") as $t) {
  [$h, $p] = explode(":", $t);
  $c = @fsockopen($h, (int) $p, $errno, $errstr, 2);
  $out[] = $t . "=" . ($c ? "open" : "closed");
  if ($c) fclose($c);
}
echo implode(" ", $out);`
	start("zrisoa", 59978, 39978, probe)
	start("zrisob", 59979, 39979, "<?php echo 'b';")

	get := func(port int, host, query string) (int, string, error) {
		hreq, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/%s", port, query), nil)
		hreq.Host = host
		hc := &http.Client{Timeout: 30 * time.Second}
		resp, err := hc.Do(hreq)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return resp.StatusCode, string(b), nil
	}
	// Both are up and answer on their own host ports.
	for _, c := range []struct {
		port int
		host string
	}{{39978, "zrisoa.test"}, {39979, "zrisob.test"}} {
		var code int
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
			if code, _, err = get(c.port, c.host, ""); err == nil && code == http.StatusOK {
				break
			}
		}
		if code != http.StatusOK {
			t.Fatalf("%s: %d %v", c.host, code, err)
		}
	}

	endpoint := func(account string) (ip, gateway string) {
		r, err := docker.c.ContainerInspect(ctx, containerName(account), client.ContainerInspectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		ep := r.Container.NetworkSettings.Networks[networkName(account)]
		if ep == nil || !ep.IPAddress.IsValid() {
			t.Fatalf("%s: no address on %s", account, networkName(account))
		}
		return ep.IPAddress.String(), ep.Gateway.String()
	}
	_, gwA := endpoint("zrisoa")
	ipB, _ := endpoint("zrisob")
	targets := []string{
		"127.0.0.1:8080", // its own web server: must be open
		ipB + ":8080",    // the other container, directly
		gwA + ":39979",   // the other account's host port, through the host
		gwA + ":39978",   // its own host port, through the host
		"host.docker.internal:39979",
	}
	_, body, err := get(39978, "zrisoa.test", "?t="+strings.Join(targets, ","))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"127.0.0.1:8080=open",
		ipB + ":8080=closed",
		gwA + ":39979=closed",
		gwA + ":39978=closed",
		"host.docker.internal:39979=closed",
	}
	if body != strings.Join(want, " ") {
		t.Fatalf("probe from zrisoa:\n got %s\nwant %s", body, strings.Join(want, " "))
	}
}
