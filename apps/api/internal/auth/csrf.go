package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"strings"
)

// CSRF tokens are stateless and bound to the current session:
//
//	token = base64url(nonce16) "." base64url(HMAC(csrfKey, nonce16 || binding))
//
// binding is the session's token hash, or "anon" before login. A token minted
// for one session is useless with another, and nothing needs to be stored.
// This sits on top of SameSite=Strict cookies and the Origin check.

// NewCSRFToken mints a token for the given binding.
func NewCSRFToken(key, binding []byte) string {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	mac := hmacSHA256(key, append(append([]byte{}, nonce...), binding...))
	return base64.RawURLEncoding.EncodeToString(nonce) + "." + base64.RawURLEncoding.EncodeToString(mac)
}

// CheckCSRFToken verifies a token against the binding in constant time.
func CheckCSRFToken(key, binding []byte, token string) bool {
	if len(token) > 128 {
		return false
	}
	n, m, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	nonce, err := base64.RawURLEncoding.DecodeString(n)
	if err != nil || len(nonce) != 16 {
		return false
	}
	mac, err := base64.RawURLEncoding.DecodeString(m)
	if err != nil {
		return false
	}
	want := hmacSHA256(key, append(append([]byte{}, nonce...), binding...))
	return hmac.Equal(mac, want)
}

// AnonBinding is the CSRF binding used when no session exists.
var AnonBinding = []byte("anon")
