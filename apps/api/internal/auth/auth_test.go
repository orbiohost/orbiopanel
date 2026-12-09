package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

func TestHashVerify(t *testing.T) {
	h := NewHasher(2)
	ctx := context.Background()
	enc, err := h.Hash(ctx, "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enc, "$argon2id$v=19$m=65536,t=3,p=2$") || NeedsRehash(enc) {
		t.Fatalf("unexpected encoding %q", enc)
	}
	if ok, err := h.Verify(ctx, "correct horse battery staple", enc); !ok || err != nil {
		t.Fatal("correct password rejected")
	}
	if ok, _ := h.Verify(ctx, "correct horse battery stapl", enc); ok {
		t.Fatal("wrong password accepted")
	}
	enc2, _ := h.Hash(ctx, "correct horse battery staple")
	if enc == enc2 {
		t.Fatal("salts must differ")
	}
}

func TestVerifyRejectsHostileHashes(t *testing.T) {
	h := NewHasher(1)
	for _, enc := range []string{
		"", "$argon2i$v=19$m=65536,t=3,p=2$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=99999999,t=3,p=2$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA", // 95 GiB
		"$argon2id$v=19$m=65536,t=999,p=2$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=18$m=65536,t=3,p=2$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=65536,t=3,p=0$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=65536,t=3,p=2$!!$aGFzaGhhc2hoYXNoaGFzaA",
	} {
		if ok, err := h.Verify(context.Background(), "x", enc); ok || err == nil {
			t.Errorf("accepted hostile hash %q", enc)
		}
	}
}

func TestHasherRespectsContext(t *testing.T) {
	h := NewHasher(1)
	h.sem <- struct{}{} // occupy the only slot
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := h.Hash(ctx, "x"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline exceeded, got %v", err)
	}
}

func TestPasswordPolicy(t *testing.T) {
	cases := []struct {
		pw, email string
		want      error
	}{
		{"short", "a@b.com", ErrPasswordTooShort},
		{strings.Repeat("x", 129), "a@b.com", ErrPasswordTooLong},
		{"qwertyuiop123", "a@b.com", ErrPasswordCommon},
		{"QWERTYUIOP123", "a@b.com", ErrPasswordCommon},
		{"aaaaaaaaaaaaaaaa", "a@b.com", ErrPasswordCommon},
		{"ababababababab", "a@b.com", ErrPasswordCommon},
		{"alice-rocks-forever-2026", "alice@b.com", ErrPasswordContainsEmail},
		{"Tr0ub4dor&3-mango-river", "admin@example.com", nil},
		{"सुरक्षितपासवर्ड२०२६", "x@y.com", nil},
	}
	for _, c := range cases {
		if got := CheckPasswordPolicy(c.pw, c.email); !errors.Is(got, c.want) {
			t.Errorf("policy(%q) = %v, want %v", c.pw, got, c.want)
		}
	}
	if len(breached()) < 50000 {
		t.Fatalf("breached list too small: %d", len(breached()))
	}
}

func TestTokens(t *testing.T) {
	a, b := NewToken(), NewToken()
	if a == b || !ValidTokenFormat(a) || len(HashToken(a)) != 32 {
		t.Fatal("token generation broken")
	}
	for _, bad := range []string{"", "short", strings.Repeat("!", 43), a + "x"} {
		if ValidTokenFormat(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestTOTP(t *testing.T) {
	k, err := GenerateTOTP("Orbiopanel", "admin@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(k.URL, "otpauth://totp/Orbiopanel:admin@example.com?") || len(k.Secret) != 32 {
		t.Fatalf("bad key %+v", k)
	}
	now := time.Unix(1_800_000_015, 0)
	opts := totp.ValidateOpts{Period: 30, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1}
	for _, d := range []int64{-30, 0, 30} {
		code, _ := totp.GenerateCodeCustom(k.Secret, now.Add(time.Duration(d)*time.Second), opts)
		step, err := MatchTOTP(k.Secret, code, now)
		if err != nil || step != (now.Unix()+d)/30 {
			t.Errorf("offset %d: step %d err %v", d, step, err)
		}
	}
	old, _ := totp.GenerateCodeCustom(k.Secret, now.Add(-90*time.Second), opts)
	if _, err := MatchTOTP(k.Secret, old, now); err == nil {
		t.Error("expired code accepted")
	}
	for _, bad := range []string{"", "12345", "1234567", "12345a", "١٢٣٤٥٦"} {
		if _, err := MatchTOTP(k.Secret, bad, now); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestBackupCodes(t *testing.T) {
	codes := GenerateBackupCodes(BackupCodeCount)
	seen := map[string]bool{}
	key := []byte("0123456789abcdef0123456789abcdef")
	for _, c := range codes {
		if len(c) != 9 || c[4] != '-' || seen[c] {
			t.Fatalf("bad code %q", c)
		}
		seen[c] = true
		n, err := NormalizeBackupCode(" " + strings.ToLower(c) + " ")
		if err != nil || n != strings.ReplaceAll(c, "-", "") {
			t.Fatalf("normalize %q: %q %v", c, n, err)
		}
		if len(HashBackupCode(key, n)) != 32 {
			t.Fatal("hash length")
		}
	}
	for _, bad := range []string{"", "ABCD", "ABCD-EFG0", "ABCD-EFGH-J", "ABCD_EFGH"} {
		if _, err := NormalizeBackupCode(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestCSRF(t *testing.T) {
	key := []byte("k1k1k1k1k1k1k1k1k1k1k1k1k1k1k1k1")
	sess := HashToken(NewToken())
	tok := NewCSRFToken(key, sess)
	if !CheckCSRFToken(key, sess, tok) {
		t.Fatal("valid token rejected")
	}
	if CheckCSRFToken(key, AnonBinding, tok) || CheckCSRFToken(key, HashToken(NewToken()), tok) {
		t.Fatal("token must be bound to its session")
	}
	if CheckCSRFToken([]byte("other-key-other-key-other-key-xx"), sess, tok) {
		t.Fatal("token must be bound to the key")
	}
	for _, bad := range []string{"", ".", "abc", tok + "x", strings.Repeat("a", 200)} {
		if CheckCSRFToken(key, sess, bad) {
			t.Errorf("accepted %q", bad)
		}
	}
}

func FuzzCSRF(f *testing.F) {
	key := []byte("k1k1k1k1k1k1k1k1k1k1k1k1k1k1k1k1")
	f.Add(NewCSRFToken(key, AnonBinding))
	f.Fuzz(func(t *testing.T, s string) {
		_ = CheckCSRFToken(key, AnonBinding, s)
	})
}

func FuzzBackupCode(f *testing.F) {
	f.Add("ABCD-EFGH")
	f.Fuzz(func(t *testing.T, s string) {
		n, err := NormalizeBackupCode(s)
		if err == nil {
			if len(n) != 8 {
				t.Fatalf("len %d", len(n))
			}
			for _, c := range n {
				if !strings.ContainsRune(backupAlphabet, c) {
					t.Fatalf("char %q", c)
				}
			}
		}
	})
}
