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
