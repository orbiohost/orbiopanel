// Package certs checks uploaded certificates, turns certificate dates into
// the panel's statuses, and looks at the certificate the edge proxy (Caddy)
// actually serves for a host.
package certs

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"strings"
	"time"
	"unicode/utf8"
)

// Statuses (certificates.status).
const (
	Pending  = "pending"
	Issued   = "issued"
	Failed   = "failed"
	Expiring = "expiring"
	Expired  = "expired"
)

// Sources (certificates.source).
const (
	SourceACME     = "acme"
	SourceUploaded = "uploaded"
)

const (
	// ExpiringWithin is when a certificate counts as expiring, or a quarter
	// of its lifetime if that is shorter (see StatusFor). Caddy renews ACME
	// certificates with a third of their lifetime left (30 days for 90-day
	// ones), so one this close to its end did not renew.
	ExpiringWithin = 14 * 24 * time.Hour
	// PendingTimeout is how long an ACME request may stay pending before it
	// is shown as failed. Caddy keeps retrying in the background.
	PendingTimeout = 15 * time.Minute
	// Size limits for an upload.
	MaxCertPEM = 32 << 10
	MaxKeyPEM  = 16 << 10
	maxChain   = 10
)

// KeyAAD binds a sealed private key to its domain, so a key copied to
// another domain's row does not decrypt.
func KeyAAD(domainID string) string { return "certificate-key:" + domainID }

// StatusFor returns issued, expiring or expired for a certificate valid
// from notBefore (zero if unknown) until notAfter. Short-lived certificates
// (days, not months) count as expiring only in the last quarter of their
// lifetime, so a fresh one is not reported as a problem.
func StatusFor(notBefore, notAfter, now time.Time) string {
	within := ExpiringWithin
	if !notBefore.IsZero() && notAfter.After(notBefore) {
		within = min(within, notAfter.Sub(notBefore)/4)
	}
	switch {
	case !now.Before(notAfter):
		return Expired
	case notAfter.Sub(now) < within:
		return Expiring
	}
	return Issued
}

// Info is what the panel shows about a certificate.
type Info struct {
	NotBefore, NotAfter time.Time
	Issuer              string
}

// InfoOf describes a leaf certificate.
func InfoOf(leaf *x509.Certificate) Info {
	issuer := leaf.Issuer.CommonName
	if issuer == "" && len(leaf.Issuer.Organization) > 0 {
		issuer = leaf.Issuer.Organization[0]
	}
	return Info{NotBefore: leaf.NotBefore, NotAfter: leaf.NotAfter, Issuer: Clean(issuer, 256)}
}

// Clean keeps printable text only, at most n bytes, so names from a
// certificate are safe to store and show.
func Clean(s string, n int) string {
	var b strings.Builder
	for _, r := range s {
		if r == utf8.RuneError || r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			continue
		}
		if b.Len()+utf8.RuneLen(r) > n {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Upload errors; the strings are the API's error codes.
var (
	ErrInvalid     = errors.New("certificate_invalid")
	ErrKeyMismatch = errors.New("certificate_key_mismatch")
	ErrWrongDomain = errors.New("certificate_wrong_domain")
	ErrExpired     = errors.New("certificate_expired")
	ErrWeakKey     = errors.New("certificate_weak_key")
)

// Upload is a checked certificate upload.
type Upload struct {
	Info
	// CertPEM and KeyPEM are re-encoded from the parsed data (leaf first,
	// then the rest of the chain; the key as PKCS #8), so nothing but the
	// certificates and the key is kept.
	CertPEM, KeyPEM string
}

// ParseUpload checks a PEM certificate chain (leaf first) and its private
// key for host: the key must match, the leaf must cover host and must not
// have expired, and the key must be RSA (2048 bits or more), ECDSA P-256 or
// P-384, or Ed25519.
func ParseUpload(host, certPEM, keyPEM string, now time.Time) (Upload, error) {
	if certPEM == "" || len(certPEM) > MaxCertPEM || keyPEM == "" || len(keyPEM) > MaxKeyPEM {
		return Upload{}, ErrInvalid
	}
	var ders [][]byte
	rest := []byte(certPEM)
	for {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		if b.Type != "CERTIFICATE" {
			return Upload{}, ErrInvalid
		}
		ders = append(ders, b.Bytes)
	}
	if len(ders) == 0 || len(ders) > maxChain || len(bytes.TrimSpace(rest)) != 0 {
		return Upload{}, ErrInvalid
	}
	leaf, err := x509.ParseCertificate(ders[0])
	if err != nil {
		return Upload{}, ErrInvalid
	}
	for _, d := range ders[1:] {
		if _, err := x509.ParseCertificate(d); err != nil {
			return Upload{}, ErrInvalid
		}
	}
	pair, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		if strings.Contains(err.Error(), "does not match") {
			return Upload{}, ErrKeyMismatch
		}
		return Upload{}, ErrInvalid
	}
	switch k := pair.PrivateKey.(type) {
	case *rsa.PrivateKey:
		if k.N.BitLen() < 2048 {
			return Upload{}, ErrWeakKey
		}
	case *ecdsa.PrivateKey:
		if k.Curve != elliptic.P256() && k.Curve != elliptic.P384() {
			return Upload{}, ErrWeakKey
		}
	case ed25519.PrivateKey:
	default:
		return Upload{}, ErrWeakKey
	}
	if leaf.VerifyHostname(host) != nil {
		return Upload{}, ErrWrongDomain
	}
	if !now.Before(leaf.NotAfter) {
		return Upload{}, ErrExpired
	}
	var c bytes.Buffer
	for _, d := range ders {
		_ = pem.Encode(&c, &pem.Block{Type: "CERTIFICATE", Bytes: d})
	}
	kder, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		return Upload{}, ErrInvalid
	}
	return Upload{
		Info:    InfoOf(leaf),
		CertPEM: c.String(),
		KeyPEM:  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kder})),
	}, nil
}

// Probe connects to the edge's HTTPS listener at addr, asks for host (SNI)
// and returns the certificate it presents, if that certificate covers host.
// It does not check who signed it: the question is what is being served,
// not whether to trust it (in development the CA is a test CA).
func Probe(ctx context.Context, addr, host string) (*x509.Certificate, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	d := tls.Dialer{
		NetDialer: &net.Dialer{},
		Config: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12,
			InsecureSkipVerify: true}, //nolint:gosec // G402: reads the served certificate; trust is not what is checked
	}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	peers := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(peers) == 0 {
		return nil, errors.New("no certificate presented")
	}
	if err := peers[0].VerifyHostname(host); err != nil {
		return nil, errors.New("the certificate presented is for another name")
	}
	return peers[0], nil
}
