package validate

import (
	"strings"
	"testing"
)

func TestAppName(t *testing.T) {
	for _, ok := range []string{"ab", "api", "my-app2", "a" + strings.Repeat("b", 31)} {
		if _, err := AppName(ok); err != nil {
			t.Errorf("refused %q", ok)
		}
	}
	for _, bad := range []string{"", "a", "1app", "App", "my--app", "app-", "a" + strings.Repeat("b", 32), "my app", "../x"} {
		if _, err := AppName(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestGitURL(t *testing.T) {
	for _, ok := range []string{
		"https://github.com/acme/shop.git", "https://gitlab.example.com/group/sub/app", " https://git.example.org:8443/a/b.git ",
		"https://8.8.8.8/repo.git", "git@github.com:acme/shop.git", "ssh://git@github.com/acme/shop.git",
		"ssh://git@git.example.com:2222/a/b", "deploy@gitlab.example.org:group/sub/repo",
	} {
		if _, err := GitURL(ok); err != nil {
			t.Errorf("refused %q", ok)
		}
	}
	for _, bad := range []string{
		"", "http://github.com/a/b", "file:///etc/passwd", "ext::sh -c id", "github.com:a/b.git", "ssh://github.com/a/b", "git@github.com", "git:pw@github.com:a/b",
		"ssh://git:pw@github.com/a/b", "git@github.com:-oProxyCommand=id", "git@github.com:../x", "git@github.com:a/b?x",
		"git@localhost:a/b", "git@10.0.0.1:a/b", "ssh://git@[::1]/a", "git@@github.com:a/b", "-o@github.com:a/b",
		"git@github.com:/abs", "ssh://git@github.com:0/a", "git@github.com:a b",
		"https://user:pass@github.com/a/b", "https://token@github.com/a/b", "https://github.com/a/b?x=1", "https://github.com/a/b#x",
		"https://localhost/a", "https://127.0.0.1/a", "https://10.0.0.1/a", "https://[::1]/a", "https://192.168.1.2/a",
		"https://github.com", "https://github.com/", "https://github.com/a/../b", "https://github.com/a b", "https://github.com/a/%2e%2e/b",
		"https://-x.com/a", "https://github.com:0/a", "https://github.com:99999/a", "https://" + strings.Repeat("a", 520) + ".com/x",
		"https://git.example.com/a\nb", "https://git.example.com/a\tb", "https://git.example.com/a\x00b", "https://github.com/a;id",
	} {
		if _, err := GitURL(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestGitBranch(t *testing.T) {
	for _, ok := range []string{"main", "release/1.2", "feature_x-y"} {
		if _, err := GitBranch(ok); err != nil {
			t.Errorf("refused %q", ok)
		}
	}
	for _, bad := range []string{"", "-x", "--upload-pack=id", "a..b", "a//b", "a/", "a.", "a.lock", "a/.b", "a@{1}", "a b", "a~1", "a^", "a:b"} {
		if _, err := GitBranch(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestAppCommandAndHealthPath(t *testing.T) {
	if c, err := AppCommand("  npm ci && npm run build  ", true); err != nil || c != "npm ci && npm run build" {
		t.Fatalf("got %q %v", c, err)
	}
	if c, err := AppCommand("", false); err != nil || c != "" {
		t.Fatalf("optional empty: %q %v", c, err)
	}
	for _, bad := range []string{"", "a\nb", "a\x00", strings.Repeat("x", 4097)} {
		if _, err := AppCommand(bad, true); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if p, err := HealthPath(""); err != nil || p != "/" {
		t.Fatalf("default health path %q %v", p, err)
	}
	for _, bad := range []string{"health", "/a b", "/\x7f", "/" + strings.Repeat("a", 200)} {
		if _, err := HealthPath(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestEnvName(t *testing.T) {
	for _, n := range []string{"DATABASE_URL", "_x", "node_env", "A1"} {
		if _, err := EnvName(n); err != nil {
			t.Errorf("%q refused", n)
		}
	}
	for _, n := range []string{"", "1A", "A-B", "A B", "PORT", "port", "Home", "PATH", "ORBIO_CMD", "orbio_x", "A=B", strings.Repeat("A", 129)} {
		if _, err := EnvName(n); err == nil {
			t.Errorf("%q accepted", n)
		}
	}
	if EnvValue("multi\nline  ") != nil || EnvValue("a\x00") == nil || EnvValue(strings.Repeat("x", MaxEnvValue+1)) == nil || EnvValue("\xff") == nil {
		t.Fatal("EnvValue")
	}
}

func FuzzAppInputs(f *testing.F) {
	for _, s := range []string{"https://github.com/a/b.git", "git@github.com:a/b.git", "ssh://git@h.com:22/a", "main", "my-app", "/healthz", "ext::sh", "file:///x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if u, err := GitURL(s); err == nil {
			ssh := IsSSHGitURL(u)
			if strings.ContainsAny(u, "?# \n\x00") || strings.HasPrefix(u, "-") || strings.Contains(u, "/../") ||
				(!ssh && (!strings.HasPrefix(u, "https://") || strings.Contains(u, "@"))) ||
				(ssh && strings.Count(u, "@") != 1) {
				t.Fatalf("accepted git url %q", u)
			}
		}
		if b, err := GitBranch(s); err == nil && (strings.HasPrefix(b, "-") || strings.Contains(b, "..")) {
			t.Fatalf("accepted branch %q", b)
		}
		if n, err := AppName(s); err == nil && !appNameRe.MatchString(n) {
			t.Fatalf("accepted name %q", n)
		}
		if n, err := EnvName(s); err == nil && (strings.ContainsAny(n, "=-. \x00") || strings.EqualFold(n, "port") ||
			strings.HasPrefix(strings.ToUpper(n), "ORBIO_")) {
			t.Fatalf("accepted variable name %q", n)
		}
		if EnvValue(s) == nil && strings.ContainsRune(s, 0) {
			t.Fatalf("accepted value %q", s)
		}
	})
}
