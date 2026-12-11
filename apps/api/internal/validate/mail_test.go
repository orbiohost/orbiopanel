package validate

import "testing"

func TestMailNames(t *testing.T) {
	for in, want := range map[string]string{"Ann": "ann", "a.b-c_d": "a.b-c_d", "1": "1"} {
		if got, err := MailLocal(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", ".", "..", "a..b", ".a", "a.", "a+b", "a b", "a@b", "a:b", "*", "ä"} {
		if got, err := MailLocal(in); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
	for in, want := range map[string]string{"Ann+tag@Example.com": "ann+tag@example.com", "a/b@example.com": "a/b@example.com"} {
		if got, err := MailTarget(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"ann", "|sh@example.com", "/etc/x@example.com", ":include:/x", "a,b@example.com", "a@b.com,c@d.com", "Ann <a@example.com>", "-a@example.com", "a@localhost"} {
		if got, err := MailTarget(in); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}
