package auth

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters (OWASP: m=64 MiB, t=3, p=2 is well above the minimum).
const (
	argonTime    uint32 = 3
	argonMemory  uint32 = 64 * 1024 // KiB
	argonThreads uint8  = 2
	argonKeyLen  uint32 = 32
	argonSaltLen        = 16

	// Hard ceilings when *verifying* stored hashes, so a tampered row
	// cannot make us allocate unbounded memory.
	maxVerifyMemory uint32 = 1024 * 1024 // 1 GiB
	maxVerifyTime   uint32 = 10
)

// Password policy error codes (translated by the frontend).
var (
	ErrPasswordTooShort      = errors.New("password_too_short")
	ErrPasswordTooLong       = errors.New("password_too_long")
	ErrPasswordCommon        = errors.New("password_common")
	ErrPasswordContainsEmail = errors.New("password_contains_email")
	errBadHash               = errors.New("malformed password hash")
)

// Hasher bounds concurrent Argon2id work (each hash uses 64 MiB).
type Hasher struct {
	sem   chan struct{}
	dummy string
}

// NewHasher creates a Hasher allowing maxConcurrent simultaneous hashes.
func NewHasher(maxConcurrent int) *Hasher {
	h := &Hasher{sem: make(chan struct{}, maxConcurrent)}
	d, err := h.Hash(context.Background(), "orbiopanel-timing-equaliser")
	if err != nil {
		panic(err)
	}
	h.dummy = d
	return h
}

func (h *Hasher) acquire(ctx context.Context) error {
	select {
	case h.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *Hasher) release() { <-h.sem }

// Hash returns a PHC-format Argon2id hash.
func (h *Hasher) Hash(ctx context.Context, password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	if err := h.acquire(ctx); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	h.release()
	enc := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads, enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// HashForMail hashes a mailbox password for the mail server, which checks it
// on every sign-in of a mail program: OWASP's lighter Argon2id setting
// (19 MiB, 2 passes) with parallelism 1, the only one libsodium verifies.
func (h *Hasher) HashForMail(ctx context.Context, password string) (string, error) {
	const memory, passes = 19 * 1024, 2
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	if err := h.acquire(ctx); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, passes, memory, 1, argonKeyLen)
	h.release()
	enc := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=1$%s$%s", argon2.Version, memory, passes, enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// Verify checks password against a PHC hash in constant time.
func (h *Hasher) Verify(ctx context.Context, password, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errBadHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errBadHash
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false, errBadHash
	}
	if m == 0 || m > maxVerifyMemory || t == 0 || t > maxVerifyTime || p == 0 {
		return false, errBadHash
	}
	enc := base64.RawStdEncoding
	salt, err := enc.DecodeString(parts[4])
	if err != nil || len(salt) < 8 {
		return false, errBadHash
	}
	want, err := enc.DecodeString(parts[5])
	if err != nil || len(want) < 16 || len(want) > 64 {
		return false, errBadHash
	}
	if err := h.acquire(ctx); err != nil {
		return false, err
	}
	got := argon2.IDKey([]byte(password), salt, t, m, p, uint32(len(want))) //nolint:gosec // len bounded above
	h.release()
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// VerifyDummy burns the same time as a real verification. Used when the
// account does not exist, so response time does not reveal which emails exist.
func (h *Hasher) VerifyDummy(ctx context.Context, password string) {
	_, _ = h.Verify(ctx, password, h.dummy)
}

// NeedsRehash reports whether a stored hash uses outdated parameters.
func NeedsRehash(encoded string) bool {
	return !strings.HasPrefix(encoded, fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$", argon2.Version, argonMemory, argonTime, argonThreads))
}

//go:embed data/breached12.txt.gz
var breachedGz []byte

var (
	breachedOnce sync.Once
	breachedSet  map[string]struct{}
)

func breached() map[string]struct{} {
	breachedOnce.Do(func() {
		breachedSet = make(map[string]struct{}, 80000)
		zr, err := gzip.NewReader(bytes.NewReader(breachedGz))
		if err != nil {
			panic("breached list corrupt: " + err.Error())
		}
		sc := bufio.NewScanner(zr)
		for sc.Scan() {
			breachedSet[sc.Text()] = struct{}{}
		}
		if err := sc.Err(); err != nil {
			panic("breached list corrupt: " + err.Error())
		}
	})
	return breachedSet
}

// CheckPasswordPolicy enforces length, breached-list, and email-similarity rules.
func CheckPasswordPolicy(password, email string) error {
	n := utf8.RuneCountInString(password)
	if n < 12 {
		return ErrPasswordTooShort
	}
	if n > 128 || len(password) > 512 {
		return ErrPasswordTooLong
	}
	lower := strings.ToLower(password)
	if _, ok := breached()[lower]; ok {
		return ErrPasswordCommon
	}
	if local, _, ok := strings.Cut(strings.ToLower(email), "@"); ok && len(local) >= 4 && strings.Contains(lower, local) {
		return ErrPasswordContainsEmail
	}
	// Reject trivially repetitive input such as "aaaaaaaaaaaa" or "abababababab".
	if distinctRunes(password) < 4 {
		return ErrPasswordCommon
	}
	return nil
}

func distinctRunes(s string) int {
	seen := map[rune]struct{}{}
	for _, r := range s {
		seen[r] = struct{}{}
	}
	return len(seen)
}
