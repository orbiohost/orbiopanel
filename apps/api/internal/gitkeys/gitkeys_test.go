package gitkeys

import (
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestNewDeployKey(t *testing.T) {
	k, err := NewDeployKey("orbiopanel-shop-api")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(k.Private), "-----BEGIN OPENSSH PRIVATE KEY-----\n") || !strings.HasPrefix(k.Public, "ssh-ed25519 ") ||
		!strings.HasSuffix(k.Public, " orbiopanel-shop-api") || !strings.HasPrefix(k.Fingerprint, "SHA256:") {
		t.Fatalf("key = %+v", k)
	}
	signer, err := ssh.ParsePrivateKey(k.Private)
	if err != nil {
		t.Fatal(err)
	}
	if fp, err := Fingerprint(k.Public); err != nil || fp != k.Fingerprint || ssh.FingerprintSHA256(signer.PublicKey()) != fp {
		t.Fatalf("fingerprint %q, %v", fp, err)
	}
	other, _ := NewDeployKey("x")
	if other.Fingerprint == k.Fingerprint {
		t.Fatal("two keys alike")
	}
}

func TestFingerprintRefusesBadKeys(t *testing.T) {
	k, _ := NewDeployKey("x")
	f := strings.Fields(k.Public)
	for _, bad := range []string{"", "ssh-ed25519", "ssh-ed25519 !!!", "ssh-rsa " + f[1], "ssh-ed25519 AAAA"} {
		if _, err := Fingerprint(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestNewWebhookSecret(t *testing.T) {
	a, _ := NewWebhookSecret()
	b, _ := NewWebhookSecret()
	if len(a) != 43 || a == b || strings.ContainsAny(a, "+/=") {
		t.Fatalf("secrets %q %q", a, b)
	}
}
