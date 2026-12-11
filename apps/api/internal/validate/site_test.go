package validate

import (
	"strings"
	"testing"
)

func TestSiteDomain(t *testing.T) {
	good := map[string]string{
		"Example.COM":          "example.com",
		" shop.example.co.in.": "shop.example.co.in", //nolint:gocritic // the surrounding space and dot are the input under test
		"münchen.de":           "xn--mnchen-3ya.de",
		"xn--mnchen-3ya.de":    "xn--mnchen-3ya.de",
		"ＥＸＡＭＰＬＥ.com":          "example.com", // full-width letters are mapped
	}
	for in, want := range good {
		if got, err := SiteDomain(in); err != nil || got != want {
			t.Errorf("SiteDomain(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"", "localhost", "*.example.com", "ex_ample.com", "1.2.3.4", "example.com:80", "http://example.com",
		"a@b.com", "exa mple.com", "example..com", "-a.com", "a.com\n}", "xn--zz.com", "\u202eexample.com",
		strings.Repeat("a", 64) + ".com", strings.Repeat("ab.", 90) + "com",
	}
	for _, in := range bad {
		if got, err := SiteDomain(in); err == nil {
			t.Errorf("SiteDomain(%q) accepted as %q", in, got)
		}
	}
	if got := DisplayDomain("xn--mnchen-3ya.de"); got != "münchen.de" {
		t.Errorf("DisplayDomain = %q", got)
	}
	// A Devanagari name under the .भारत TLD round-trips.
	hi, err := SiteDomain("हिन्दी.भारत")
	if err != nil || !strings.HasPrefix(hi, "xn--") || !strings.HasSuffix(hi, ".xn--h2brj9c") {
		t.Fatalf("SiteDomain(हिन्दी.भारत) = %q, %v", hi, err)
	}
	if got := DisplayDomain(hi); got != "हिन्दी.भारत" {
		t.Errorf("DisplayDomain(%q) = %q", hi, got)
	}
}

func TestDocRoot(t *testing.T) {
	good := map[string]string{
		"sites/example.com/public": "sites/example.com/public",
		"/public_html/":            "public_html",
		"a-b/c_d/e.f":              "a-b/c_d/e.f",
	}
	for in, want := range good {
		if got, err := DocRoot(in); err != nil || got != want {
			t.Errorf("DocRoot(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"", "/", ".", "..", "../etc", "a/../b", "a//b", "a/./b", ".hidden", "a/.git", "logs", "logs/x", "tmp",
		"a b", "a\nb", "a\\b", "ü", strings.Repeat("a/", 17) + "a", strings.Repeat("a", 256),
	}
	for _, in := range bad {
		if got, err := DocRoot(in); err == nil {
			t.Errorf("DocRoot(%q) accepted as %q", in, got)
		}
	}
	if got := DefaultDocRoot("example.com"); got != "sites/example.com/public" {
		t.Errorf("DefaultDocRoot = %q", got)
	}
	if _, err := DocRoot(DefaultDocRoot("xn--mnchen-3ya.de")); err != nil {
		t.Errorf("default doc root for an IDN is invalid: %v", err)
	}
}

func FuzzSiteInputs(f *testing.F) {
	for _, s := range []string{"example.com", "münchen.de", "../x", "a/b", "*.x.com", "\u202e"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if got, err := SiteDomain(s); err == nil {
			if _, err := Domain(got); err != nil {
				t.Fatalf("SiteDomain(%q) = %q fails Domain", s, got)
			}
			if again, err := SiteDomain(got); err != nil || again != got {
				t.Fatalf("SiteDomain not idempotent: %q -> %q (%v)", got, again, err)
			}
			if _, err := DocRoot(DefaultDocRoot(got)); err != nil {
				t.Fatalf("default doc root for %q is invalid", got)
			}
		}
		if got, err := DocRoot(s); err == nil {
			for seg := range strings.SplitSeq(got, "/") {
				if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
					t.Fatalf("DocRoot(%q) accepted segment %q", s, seg)
				}
			}
			if strings.ContainsAny(got, "\\\x00\n ") {
				t.Fatalf("DocRoot(%q) accepted %q", s, got)
			}
		}
	})
}
