package certs

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"
)

type testCert struct {
	certPEM, keyPEM string
	cert            tls.Certificate
}

func makeCert(t testing.TB, key crypto.Signer, notAfter time.Time, issuer *x509.Certificate, issuerKey crypto.Signer, names ...string) (testCert, *x509.Certificate) {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    notAfter.Add(-90 * 24 * time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:         issuer == nil, BasicConstraintsValid: true,
	}
	parent, parentKey := tmpl, key
	if issuer != nil {
		parent, parentKey = issuer, issuerKey
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, key.Public(), parentKey)
	if err != nil {
		t.Fatal(err)
	}
	kder, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	c := testCert{
		certPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		keyPEM:  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kder})),
	}
	c.cert, err = tls.X509KeyPair([]byte(c.certPEM), []byte(c.keyPEM))
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	return c, leaf
}

func ecKey(t testing.TB) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestStatusFor(t *testing.T) {
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	cases := map[time.Duration]string{
		60 * 24 * time.Hour: Issued,
		ExpiringWithin:      Issued,
		13 * 24 * time.Hour: Expiring,
		time.Second:         Expiring,
		0:                   Expired,
		-time.Hour:          Expired,
	}
	for d, want := range cases {
		// A 90-day certificate, and one whose start is unknown, use 14 days.
		if got := StatusFor(now.Add(d-90*24*time.Hour), now.Add(d), now); got != want {
			t.Errorf("90-day, %v left: %s, want %s", d, got, want)
		}
		if got := StatusFor(time.Time{}, now.Add(d), now); got != want {
			t.Errorf("unknown start, %v left: %s, want %s", d, got, want)
		}
	}
	// Short-lived (6-day) certificates: expiring only in their last 36 hours.
	short := map[time.Duration]string{
		5 * 24 * time.Hour: Issued,
		37 * time.Hour:     Issued,
		35 * time.Hour:     Expiring,
		-time.Minute:       Expired,
	}
	for d, want := range short {
		if got := StatusFor(now.Add(d-6*24*time.Hour), now.Add(d), now); got != want {
			t.Errorf("6-day, %v left: %s, want %s", d, got, want)
		}
	}
}

func TestParseUpload(t *testing.T) {
	now := time.Now()
	soon := now.Add(60 * 24 * time.Hour)
	good, _ := makeCert(t, ecKey(t), soon, nil, nil, "shop.example.com", "www.shop.example.com")
	other, _ := makeCert(t, ecKey(t), soon, nil, nil, "shop.example.com")
	wildcard, _ := makeCert(t, ecKey(t), soon, nil, nil, "*.example.com")
	expired, _ := makeCert(t, ecKey(t), now.Add(-time.Hour), nil, nil, "shop.example.com")
	weakKey, err := rsa.GenerateKey(rand.Reader, 1024) //nolint:gosec // G403: the weak key is what this test refuses
	if err != nil {
		t.Fatal(err)
	}
	weak, _ := makeCert(t, weakKey, soon, nil, nil, "shop.example.com")
	caKey := ecKey(t)
	_, caLeaf := makeCert(t, caKey, soon, nil, nil, "Test CA")
	ca, _ := makeCert(t, caKey, soon, nil, nil, "Test CA")
	leafKey := ecKey(t)
	chained, _ := makeCert(t, leafKey, soon, caLeaf, caKey, "shop.example.com")

	up, err := ParseUpload("shop.example.com", good.certPEM, good.keyPEM, now)
	if err != nil {
		t.Fatal(err)
	}
	if !up.NotAfter.Equal(soon.Truncate(time.Second)) || up.Issuer != "shop.example.com" {
		t.Errorf("info = %+v", up.Info)
	}
	if !strings.HasPrefix(up.KeyPEM, "-----BEGIN PRIVATE KEY-----") {
		t.Error("key not re-encoded as PKCS #8")
	}
	if _, err := ParseUpload("www.shop.example.com", good.certPEM, good.keyPEM, now); err != nil {
		t.Error("second name refused:", err)
	}
	if _, err := ParseUpload("a.example.com", wildcard.certPEM, wildcard.keyPEM, now); err != nil {
		t.Error("wildcard refused:", err)
	}
	ch, err := ParseUpload("shop.example.com", chained.certPEM+ca.certPEM, chained.keyPEM, now)
	if err != nil {
		t.Fatal("chain refused:", err)
	}
	if strings.Count(ch.CertPEM, "BEGIN CERTIFICATE") != 2 || ch.Issuer != "Test CA" {
		t.Errorf("chain = %d certs, issuer %q", strings.Count(ch.CertPEM, "BEGIN CERTIFICATE"), ch.Issuer)
	}

	bad := []struct {
		name, host, cert, key string
		want                  error
	}{
		{"empty", "shop.example.com", "", good.keyPEM, ErrInvalid},
		{"junk", "shop.example.com", "hello", good.keyPEM, ErrInvalid},
		{"trailing text", "shop.example.com", good.certPEM + "<script>", good.keyPEM, ErrInvalid},
		{"key as cert", "shop.example.com", good.keyPEM, good.keyPEM, ErrInvalid},
		{"too large", "shop.example.com", good.certPEM + strings.Repeat(" ", MaxCertPEM), good.keyPEM, ErrInvalid},
		{"mismatch", "shop.example.com", good.certPEM, other.keyPEM, ErrKeyMismatch},
		{"wrong domain", "other.example.org", good.certPEM, good.keyPEM, ErrWrongDomain},
		{"wildcard too deep", "a.b.example.com", wildcard.certPEM, wildcard.keyPEM, ErrWrongDomain},
		{"expired", "shop.example.com", expired.certPEM, expired.keyPEM, ErrExpired},
		{"weak key", "shop.example.com", weak.certPEM, weak.keyPEM, ErrWeakKey},
	}
	for _, c := range bad {
		if _, err := ParseUpload(c.host, c.cert, c.key, now); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
}

func TestClean(t *testing.T) {
	if got := Clean("Let's Encrypt\x00 R11\u202e", 256); got != "Let's Encrypt R11" {
		t.Errorf("Clean = %q", got)
	}
	if got := Clean(strings.Repeat("é", 10), 5); got != "éé" {
		t.Errorf("Clean cut = %q", got)
	}
}

func TestProbe(t *testing.T) {
	c, _ := makeCert(t, ecKey(t), time.Now().Add(time.Hour), nil, nil, "shop.example.com")
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if h.ServerName == "unknown.example.com" {
				return nil, errors.New("no certificate")
			}
			return &c.cert, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				_ = conn.(*tls.Conn).Handshake()
				_ = conn.Close()
			}(conn)
		}
	}()
	ctx := context.Background()
	leaf, err := Probe(ctx, l.Addr().String(), "shop.example.com")
	if err != nil || leaf.Subject.CommonName != "shop.example.com" {
		t.Fatalf("probe: %v", err)
	}
	if _, err := Probe(ctx, l.Addr().String(), "other.example.com"); err == nil {
		t.Error("a certificate for another name was accepted")
	}
	if _, err := Probe(ctx, l.Addr().String(), "unknown.example.com"); err == nil {
		t.Error("a failed handshake was accepted")
	}
}

func FuzzParseUpload(f *testing.F) {
	c, _ := makeCert(f, ecKey(f), time.Now().Add(time.Hour), nil, nil, "shop.example.com")
	f.Add("shop.example.com", c.certPEM, c.keyPEM)
	f.Add("x.example.com", "-----BEGIN CERTIFICATE-----\n-----END CERTIFICATE-----\n", "")
	f.Fuzz(func(t *testing.T, host, cert, key string) {
		up, err := ParseUpload(host, cert, key, time.Now())
		if err != nil {
			return
		}
		// Whatever was accepted re-parses and matches.
		if _, err := ParseUpload(host, up.CertPEM, up.KeyPEM, time.Now()); err != nil {
			t.Fatalf("normalised upload refused: %v", err)
		}
		if strings.Contains(up.CertPEM, "PRIVATE") {
			t.Fatal("key material in the certificate chain")
		}
	})
}
