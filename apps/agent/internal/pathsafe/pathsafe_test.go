package pathsafe

import (
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	ok := map[string]string{
		"":                ".",
		".":               ".",
		"public_html":     "public_html",
		"a/b/c.txt":       "a/b/c.txt",
		"a//b/./c":        "a/b/c",
		"wp-content/":     "wp-content",
		"ünïcode/файл.md": "ünïcode/файл.md",
	}
	for in, want := range ok {
		got, err := Clean(in)
		if err != nil || got != want {
			t.Errorf("Clean(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"/etc/passwd", "..", "../x", "a/../../b", "a/..", "a\x00b", "a\nb", `a\..\b`,
		strings.Repeat("a", MaxPathLen+1), "\xff\xfe",
	}
	for _, in := range bad {
		if got, err := Clean(in); err == nil {
			t.Errorf("Clean(%q) = %q; want error", in, got)
		}
	}
}

func FuzzClean(f *testing.F) {
	for _, s := range []string{"a/b", "../x", "/abs", "a/./b", "a\x00"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		got, err := Clean(in)
		if err != nil {
			return
		}
		if strings.HasPrefix(got, "/") || got == ".." || strings.HasPrefix(got, "../") || strings.Contains(got, "/../") || strings.HasSuffix(got, "/..") {
			t.Fatalf("Clean(%q) escaped: %q", in, got)
		}
		if strings.ContainsRune(got, 0) {
			t.Fatalf("NUL in output")
		}
		again, err := Clean(got)
		if err != nil || again != got {
			t.Fatalf("not idempotent: %q -> %q -> %q (%v)", in, got, again, err)
		}
	})
}
