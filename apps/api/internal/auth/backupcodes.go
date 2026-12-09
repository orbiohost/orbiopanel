package auth

import (
	"crypto/rand"
	"errors"
	"strings"
)

// Backup codes: 10 single-use codes like "K7QD-M2XP", 40 bits each, from an
// alphabet without look-alike characters. Stored as HMAC-SHA256 with a key
// derived from the master key: a stolen database alone cannot be brute-forced,
// and verification stays fast (Argon2id x 10 codes per attempt would be a DoS lever).
const (
	BackupCodeCount = 10
	backupAlphabet  = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ" // 32 symbols, no 0/O/1/I
)

// ErrBackupCodeFormat is returned when input cannot be a backup code.
var ErrBackupCodeFormat = errors.New("invalid_code")

// GenerateBackupCodes returns n display-formatted codes.
func GenerateBackupCodes(n int) []string {
	out := make([]string, n)
	buf := make([]byte, 8)
	for i := range out {
		if _, err := rand.Read(buf); err != nil {
			panic(err)
		}
		var sb strings.Builder
		for j, b := range buf {
			if j == 4 {
				sb.WriteByte('-')
			}
			sb.WriteByte(backupAlphabet[b&31]) // 256 is a multiple of 32: no modulo bias
		}
		out[i] = sb.String()
	}
	return out
}

// NormalizeBackupCode upper-cases and strips spaces/dashes; returns an error
// unless exactly 8 alphabet characters remain.
func NormalizeBackupCode(s string) (string, error) {
	var sb strings.Builder
	for _, r := range strings.ToUpper(s) {
		switch {
		case r == '-' || r == ' ':
			continue
		case strings.ContainsRune(backupAlphabet, r):
			sb.WriteRune(r)
		default:
			return "", ErrBackupCodeFormat
		}
	}
	if sb.Len() != 8 {
		return "", ErrBackupCodeFormat
	}
	return sb.String(), nil
}

// HashBackupCode returns HMAC(key, normalized code).
func HashBackupCode(key []byte, normalized string) []byte {
	return hmacSHA256(key, []byte("backup-code:"+normalized))
}
