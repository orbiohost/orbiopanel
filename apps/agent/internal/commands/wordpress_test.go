package commands

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

func TestWpErrorLine(t *testing.T) {
	for in, want := range map[string]string{
		"": "WP-CLI failed",
		"Warning: x\nError: Database connection.\n":               "Database connection.",
		"Error: Parameter errors:\n unknown --prompt parameter\n": "Parameter errors: unknown --prompt parameter",
		"Error: first\nsomething\nError: second":                  "second",
		"just text\nlast line\n":                                  "last line",
		"Error: bell\a in it":                                     "bell  in it",
	} {
		if got := wpErrorLine(in); got != want {
			t.Errorf("wpErrorLine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWpSlugs(t *testing.T) {
	ok, err := checkSlugs([]string{"akismet", "litespeed-cache", "akismet", "My.Plugin_2"})
	if err != nil || !slices.Equal(ok, []string{"akismet", "litespeed-cache", "My.Plugin_2"}) {
		t.Fatalf("checkSlugs = %v, %v", ok, err)
	}
	for _, bad := range []string{"", "-x", "--require=/tmp/a.php", "a b", "a/b", "../x", strings.Repeat("a", 101)} {
		if _, err := checkSlugs([]string{bad}); err == nil {
			t.Errorf("slug %q accepted", bad)
		}
	}
	if _, err := checkSlugs(make([]string, wpMaxUpdates+1)); err == nil {
		t.Error("too many slugs accepted")
	}
}

func wpInstallReq() *agentv1.WpInstallRequest {
	return &agentv1.WpInstallRequest{
		Meta: meta(), Account: ref("shop", 20010),
		Site: &agentv1.WpSite{DocRoot: "sites/a/public", PhpVersion: "8.4", SiteId: siteA},
		Url:  "https://shop.example.com", Title: "Shop", AdminUser: "editor", AdminEmail: "me@example.com",
		AdminPassword: "Abcdefghijklmnopqrstuvwx", DbName: "shop_wp_abc123", DbUser: "shop_wp_abc123",
		DbPassword: strings.Repeat("A", 26),
	}
}

// Every field of an install is checked before anything runs.
func TestWpInstallValidation(t *testing.T) {
	s := &Service{Databases: DatabasesConfig{Socket: "/run/mysqld/mysqld.sock"}}
	if err := s.checkInstall("shop", wpInstallReq()); err != nil {
		t.Fatalf("valid request refused: %v", err)
	}
	cases := map[string]func(r *agentv1.WpInstallRequest){
		"url with path":         func(r *agentv1.WpInstallRequest) { r.Url = "https://shop.example.com/blog" },
		"url with credentials":  func(r *agentv1.WpInstallRequest) { r.Url = "https://u:p@shop.example.com" },
		"url ftp":               func(r *agentv1.WpInstallRequest) { r.Url = "ftp://shop.example.com" },
		"url with port":         func(r *agentv1.WpInstallRequest) { r.Url = "http://shop.example.com:8080" },
		"empty title":           func(r *agentv1.WpInstallRequest) { r.Title = " " },
		"title with newline":    func(r *agentv1.WpInstallRequest) { r.Title = "a\nb" },
		"user with space":       func(r *agentv1.WpInstallRequest) { r.AdminUser = "a b" },
		"user as option":        func(r *agentv1.WpInstallRequest) { r.AdminUser = "" },
		"email with name":       func(r *agentv1.WpInstallRequest) { r.AdminEmail = "Me <me@example.com>" },
		"email as option":       func(r *agentv1.WpInstallRequest) { r.AdminEmail = "-x@example.com" },
		"short password":        func(r *agentv1.WpInstallRequest) { r.AdminPassword = "short" },
		"password with symbols": func(r *agentv1.WpInstallRequest) { r.AdminPassword = "Abcdefghijklmnopqrstuv'x" },
		"other account's db":    func(r *agentv1.WpInstallRequest) { r.DbName = "other_wp" },
		"other account's user":  func(r *agentv1.WpInstallRequest) { r.DbUser = "other_wp" },
		"db password format":    func(r *agentv1.WpInstallRequest) { r.DbPassword = "pass'word" },
		"locale":                func(r *agentv1.WpInstallRequest) { r.Locale = "--require" },
	}
	for name, edit := range cases {
		r := wpInstallReq()
		edit(r)
		if err := s.checkInstall("shop", r); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	off := &Service{}
	if err := off.checkInstall("shop", wpInstallReq()); err == nil {
		t.Error("accepted with databases off")
	}
}

// The WP-CLI command line: the phar run by PHP directly, strict arguments,
// as the account's uid, secrets on stdin only; a stopped container is refused.
func TestWpCommandLine(t *testing.T) {
	s, h, d := newRuntimeService(t)
	_ = h
	ctx := context.Background()
	site := &agentv1.WpSite{DocRoot: "sites/a/public", PhpVersion: "8.4", SiteId: siteA}
	account := ref("shop", 20010)
	_, err := s.WpList(ctx, &agentv1.WpListRequest{Meta: meta(), Account: account, Site: site})
	wantCode(t, err, codes.FailedPrecondition, "wp_runtime_not_running")

	d.containers[containerName("shop")] = &fakeCtr{state: "running"}
	d.execFn = func(_ string, spec execSpec) (execResult, error) {
		return execResult{ExitCode: 1, Stderr: []byte("Error: nope")}, nil
	}
	_, err = s.WpList(ctx, &agentv1.WpListRequest{Meta: meta(), Account: account, Site: site})
	wantCode(t, err, codes.FailedPrecondition, "wp_not_installed")
	spec := d.execs[0]
	if spec.User != "20010:20011" || spec.Stdin != nil {
		t.Fatalf("exec spec = %+v", spec)
	}
	want := []string{"timeout", "-k", "10", "60", "/usr/local/lsws/lsphp84/bin/php", "-d", "memory_limit=256M", "-d", "max_execution_time=0",
		wpPhar, "--path=/home/site/sites/a/public", "--no-color", "core", "is-installed"}
	if !slices.Equal(spec.Cmd, want) {
		t.Fatalf("cmd = %q", spec.Cmd)
	}
	if !slices.Contains(spec.Env, "WP_CLI_STRICT_ARGS_MODE=1") {
		t.Fatalf("env = %q", spec.Env)
	}

	for name, s2 := range map[string]*agentv1.WpSite{
		"bad doc root": {DocRoot: "../x", PhpVersion: "8.4", SiteId: siteA},
		"bad php":      {DocRoot: "sites/a", PhpVersion: "7.4", SiteId: siteA},
		"bad site id":  {DocRoot: "sites/a", PhpVersion: "8.4", SiteId: "x"},
	} {
		_, err := s.WpList(ctx, &agentv1.WpListRequest{Meta: meta(), Account: account, Site: s2})
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Network failures talking to wordpress.org are retried; other failures are not.
func TestWpNetRetries(t *testing.T) {
	s, _, d := newRuntimeService(t)
	old := wpRetryWait
	wpRetryWait = 0
	t.Cleanup(func() { wpRetryWait = old })
	tg := wpTarget{name: "shop", uid: 20010, gid: 20011, docRoot: "sites/a/public", php: "84"}

	calls := 0
	d.execFn = func(string, execSpec) (execResult, error) {
		calls++
		if calls < 3 {
			return execResult{ExitCode: 1, Stderr: []byte("Error: Failed to get url: cURL error 6: Could not resolve host: downloads.wordpress.org.")}, nil
		}
		return execResult{Stdout: []byte("ok")}, nil
	}
	out, err := s.wpNet(context.Background(), tg, "download", time.Minute, nil, nil, "core", "download")
	if err != nil || string(out) != "ok" || calls != 3 {
		t.Fatalf("after two network failures: %q %v (%d calls)", out, err, calls)
	}

	calls = 0
	d.execFn = func(string, execSpec) (execResult, error) {
		calls++
		return execResult{ExitCode: 1, Stderr: []byte("Error: cURL error 6: Could not resolve host")}, nil
	}
	if _, err := s.wpNet(context.Background(), tg, "download", time.Minute, nil, nil, "core", "download"); err == nil || calls != wpRetries {
		t.Fatalf("always failing: %v (%d calls)", err, calls)
	}

	calls = 0
	d.execFn = func(string, execSpec) (execResult, error) {
		calls++
		return execResult{ExitCode: 1, Stderr: []byte("Error: The checksum does not match.")}, nil
	}
	if _, err := s.wpNet(context.Background(), tg, "verify_checksums", time.Minute, nil, nil, "core", "verify-checksums"); err == nil || calls != 1 {
		t.Fatalf("a checksum failure was retried: %v (%d calls)", err, calls)
	}
}
