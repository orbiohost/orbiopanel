package crypto

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func mustRing(t *testing.T, lines ...string) *Keyring {
	t.Helper()
	k, err := ParseKeyring([]byte(strings.Join(lines, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpenRoundTrip(t *testing.T) {
	l1, _ := GenerateKeyLine(1)
	k := mustRing(t, "# test", l1)
	ct, err := k.Seal([]byte("JBSWY3DPEHPK3PXP"), "user_totp:abc")
	if err != nil {
		t.Fatal(err)
	}
	pt, err := k.Open(ct, "user_totp:abc")
	if err != nil || string(pt) != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("round trip: %q %v", pt, err)
	}
	if _, err := k.Open(ct, "user_totp:other"); !errors.Is(err, ErrDecrypt) {
		t.Fatal("ciphertext must be bound to its context")
	}
	ct[len(ct)-1] ^= 1
	if _, err := k.Open(ct, "user_totp:abc"); !errors.Is(err, ErrDecrypt) {
		t.Fatal("tampering must be detected")
	}
	ct2, _ := k.Seal([]byte("JBSWY3DPEHPK3PXP"), "user_totp:abc")
	if bytes.Equal(ct[:len(ct)-1], ct2[:len(ct2)-1]) {
		t.Fatal("nonces must differ")
	}
}

func TestRotation(t *testing.T) {
	l1, _ := GenerateKeyLine(1)
	l2, _ := GenerateKeyLine(2)
	old := mustRing(t, l1)
	ct, _ := old.Seal([]byte("secret"), "x")
	rotated := mustRing(t, l1, l2)
	if pt, err := rotated.Open(ct, "x"); err != nil || string(pt) != "secret" {
		t.Fatal("old ciphertext must still open after rotation")
	}
	ct2, _ := rotated.Seal([]byte("secret"), "x")
	if ct2[4] != 2 {
		t.Fatal("new ciphertext must use the newest key")
	}
	if _, err := old.Open(ct2, "x"); err == nil {
		t.Fatal("old ring must not open new-key ciphertext")
	}
	if !bytes.Equal(old.DeriveKey("csrf"), rotated.DeriveKey("csrf")) {
		t.Fatal("derived keys must be stable across rotation")
	}
	if bytes.Equal(rotated.DeriveKey("csrf"), rotated.DeriveKey("backup-codes")) {
		t.Fatal("derived keys must be purpose-separated")
	}
}

func TestParseKeyringRejects(t *testing.T) {
	bad := []string{
		"",
		"# only comment",
		"v1 notbase64!!",
		"v1 c2hvcnQ=",
		"x1 " + strings.Repeat("A", 44),
		"v0 AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		"v1 AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\nv1 AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
	}
	for _, b := range bad {
		if _, err := ParseKeyring([]byte(b)); err == nil {
			t.Errorf("accepted %q", b)
		}
	}
}

func FuzzOpen(f *testing.F) {
	l1, _ := GenerateKeyLine(1)
	k, _ := ParseKeyring([]byte(l1))
	ct, _ := k.Seal([]byte("x"), "a")
	f.Add(ct)
	f.Add([]byte{1, 0, 0, 0, 1})
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = k.Open(b, "a") // must never panic
	})
}
