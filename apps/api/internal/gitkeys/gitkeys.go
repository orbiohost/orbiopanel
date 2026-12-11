// Package gitkeys makes apps' deploy keys and webhook secrets and describes
// SSH host keys (PLAN P2-D5, P2-D6).
package gitkeys

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

// DeployKeyAAD binds a sealed deploy key to its app.
func DeployKeyAAD(appID uuid.UUID) string { return "app_deploy_key:" + appID.String() }

// WebhookAAD binds a sealed webhook secret to its app.
func WebhookAAD(appID uuid.UUID) string { return "app_webhook:" + appID.String() }

// DeployKey is a new Ed25519 key pair: the OpenSSH private key (to seal) and
// the public key as one authorized_keys line (to show).
type DeployKey struct {
	Private     []byte
	Public      string
	Fingerprint string
}

// NewDeployKey makes a key pair; comment names it in the Git host's list.
func NewDeployKey(comment string) (DeployKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return DeployKey{}, err
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return DeployKey{}, err
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		return DeployKey{}, err
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))) + " " + comment
	return DeployKey{Private: pem.EncodeToMemory(block), Public: line, Fingerprint: ssh.FingerprintSHA256(sp)}, nil
}

// Fingerprint returns the SHA-256 fingerprint ("SHA256:...") of a public key
// given as "<type> <base64> [comment]".
func Fingerprint(key string) (string, error) {
	f := strings.Fields(key)
	if len(f) < 2 {
		return "", errors.New("gitkeys: not a public key")
	}
	raw, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil {
		return "", err
	}
	pk, err := ssh.ParsePublicKey(raw)
	if err != nil {
		return "", err
	}
	if pk.Type() != f[0] {
		return "", errors.New("gitkeys: key type mismatch")
	}
	return ssh.FingerprintSHA256(pk), nil
}

// NewWebhookSecret is 32 random bytes, base64url without padding (43
// characters), for GitHub's HMAC or GitLab's token.
func NewWebhookSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
