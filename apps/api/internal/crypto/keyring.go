// Package crypto protects secrets at rest with AES-256-GCM using a master
// key ring stored outside the database.
//
// Key file format (mode 0400/0600, owned by the API user), one key per line:
//
//	# comment
//	v1 <base64 of 32 random bytes>
//	v2 <base64 of 32 random bytes>
//
// The highest version encrypts; any listed version decrypts, so keys can be
// rotated by appending a line and re-encrypting at leisure.
//
// Sealed format: 0x01 | key version (uint32 BE) | 12-byte nonce | ciphertext+tag.
// Every Seal binds an "additional data" context string (e.g. "user_totp:<uuid>")
// so a ciphertext copied to another row or purpose will not decrypt.
package crypto

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
)

const formatV1 = 0x01

// ErrDecrypt is returned for any failure to open a sealed value.
var ErrDecrypt = errors.New("decrypt failed")

// Keyring holds the master keys.
type Keyring struct {
	keys    map[uint32][]byte
	active  uint32
	rootKey []byte // lowest version; used for stable derived HMAC keys
}

// LoadKeyringFile reads a key file and refuses one readable by group/others.
func LoadKeyringFile(path string) (*Keyring, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("master key: %w", err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("master key %s must not be accessible by group/others (mode %v)", path, st.Mode().Perm())
	}
	b, err := os.ReadFile(path) //nolint:gosec // operator-configured path
	if err != nil {
		return nil, fmt.Errorf("master key: %w", err)
	}
	return ParseKeyring(b)
}

// ParseKeyring parses the key file format described in the package doc.
func ParseKeyring(b []byte) (*Keyring, error) {
	kr := &Keyring{keys: map[uint32][]byte{}}
	sc := bufio.NewScanner(bytes.NewReader(b))
	lowest := uint32(0)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		ver, enc, ok := strings.Cut(line, " ")
		if !ok || !strings.HasPrefix(ver, "v") {
			return nil, errors.New("master key: malformed line")
		}
		n, err := strconv.ParseUint(ver[1:], 10, 32)
		if err != nil || n == 0 {
			return nil, errors.New("master key: bad version")
		}
		key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(enc))
		if err != nil || len(key) != 32 {
			return nil, errors.New("master key: each key must be 32 bytes, base64")
		}
		v := uint32(n)
		if _, dup := kr.keys[v]; dup {
			return nil, errors.New("master key: duplicate version")
		}
		kr.keys[v] = key
		if v > kr.active {
			kr.active = v
		}
		if lowest == 0 || v < lowest {
			lowest = v
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(kr.keys) == 0 {
		return nil, errors.New("master key: no keys")
	}
	kr.rootKey = kr.keys[lowest]
	return kr, nil
}

// GenerateKeyLine returns a fresh "vN <base64>" line for the key file.
func GenerateKeyLine(version uint32) (string, error) {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return "", err
	}
	return fmt.Sprintf("v%d %s", version, base64.StdEncoding.EncodeToString(k)), nil
}

func (k *Keyring) aead(ver uint32) (cipher.AEAD, error) {
	key, ok := k.keys[ver]
	if !ok {
		return nil, ErrDecrypt
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

// Seal encrypts plaintext bound to the context string aad.
func (k *Keyring) Seal(plaintext []byte, aad string) ([]byte, error) {
	g, err := k.aead(k.active)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 5, 5+g.NonceSize()+len(plaintext)+g.Overhead())
	out[0] = formatV1
	binary.BigEndian.PutUint32(out[1:5], k.active)
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out = append(out, nonce...)
	return g.Seal(out, nonce, plaintext, []byte(aad)), nil
}

// Open decrypts a value produced by Seal with the same aad.
func (k *Keyring) Open(sealed []byte, aad string) ([]byte, error) {
	if len(sealed) < 5 || sealed[0] != formatV1 {
		return nil, ErrDecrypt
	}
	g, err := k.aead(binary.BigEndian.Uint32(sealed[1:5]))
	if err != nil {
		return nil, ErrDecrypt
	}
	rest := sealed[5:]
	if len(rest) < g.NonceSize()+g.Overhead() {
		return nil, ErrDecrypt
	}
	pt, err := g.Open(nil, rest[:g.NonceSize()], rest[g.NonceSize():], []byte(aad))
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}

// DeriveKey returns a 32-byte subkey for a fixed purpose (e.g. "csrf", "backup-codes"),
// derived with HKDF-SHA256 from the root (lowest-version) key so it stays stable
// across encryption-key rotation.
func (k *Keyring) DeriveKey(purpose string) []byte {
	out, err := hkdf.Key(sha256.New, k.rootKey, nil, "orbiopanel/"+purpose, 32)
	if err != nil {
		panic(err) // only possible for invalid lengths, which are constant here
	}
	return out
}
