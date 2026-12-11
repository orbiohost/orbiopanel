//go:build integration

package httpapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
)

// testCert returns a self-signed certificate for host and its key, both PEM.
func testCert(t *testing.T, host string, notAfter time.Time) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    notAfter.Add(-365 * 24 * time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kder, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kder}))
}

// siteDomains returns a site's domains by name.
func siteDomains(b *browser, siteID string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, d := range b.must(200, "GET", "/api/v1/sites/"+siteID, nil)["domains"].([]any) {
		m := d.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}

func TestCertificatesAndRedirects(t *testing.T) {
	// The dev DNS server answers 127.0.0.1 and ::1 for every name, so DNS checks pass.
	t.Setenv("ORBIO_SERVER_IPS", "127.0.0.1,::1")
	e := newEnv(t)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)

	domain := uniqueDomain()
	out := b.must(202, "POST", "/api/v1/accounts/"+acc.ID.String()+"/sites",
		map[string]any{"domain": domain, "add_www": true, "php_version": ""})
	siteID := out["site"].(map[string]any)["id"].(string)
	e.finishJob(acc.ID)
	ds := siteDomains(b, siteID)
	apex, www := ds[domain], ds["www."+domain]
	if apex["redirect_to_primary"] != false || www["redirect_to_primary"] != true {
		t.Fatalf("new site redirects: %v %v", apex, www)
	}
	apexID, wwwID := apex["id"].(string), www["id"].(string)

	// Redirects: the primary cannot redirect to itself; others can be toggled.
	if code, r := b.do("PATCH", "/api/v1/domains/"+apexID, map[string]any{"redirect_to_primary": true}); code != 409 || r["detail"] != "domain_is_primary" {
		t.Fatalf("redirect primary: %d %v", code, r)
	}
	b.must(202, "PATCH", "/api/v1/domains/"+wwwID, map[string]any{"redirect_to_primary": false})
	e.finishJob(acc.ID)
	if siteDomains(b, siteID)["www."+domain]["redirect_to_primary"] != false {
		t.Fatal("redirect not turned off")
	}

	// Automatic certificate: recorded as pending until the worker sees it served.
	b.must(202, "POST", "/api/v1/domains/"+apexID+"/certificate", nil)
	e.finishJob(acc.ID)
	c, _ := siteDomains(b, siteID)[domain]["certificate"].(map[string]any)
	if c == nil || c["source"] != "acme" || c["status"] != "pending" {
		t.Fatalf("acme certificate = %v", c)
	}
	// Only an uploaded certificate can be removed.
	if code, r := b.do("DELETE", "/api/v1/domains/"+apexID+"/certificate", nil); code != 409 || r["detail"] != "certificate_not_uploaded" {
		t.Fatalf("delete acme: %d %v", code, r)
	}

	// Uploads are checked before anything is stored.
	good, goodKey := testCert(t, domain, time.Now().Add(90*24*time.Hour))
	other, otherKey := testCert(t, "other-"+domain, time.Now().Add(90*24*time.Hour))
	old, oldKey := testCert(t, domain, time.Now().Add(-time.Hour))
	for _, tc := range []struct {
		name, cert, key, want string
	}{
		{"garbage", "not a certificate", goodKey, "certificate_invalid"},
		{"wrong domain", other, otherKey, "certificate_wrong_domain"},
		{"key mismatch", good, otherKey, "certificate_key_mismatch"},
		{"expired", old, oldKey, "certificate_expired"},
	} {
		code, r := b.do("PUT", "/api/v1/domains/"+apexID+"/certificate", map[string]any{"certificate": tc.cert, "private_key": tc.key})
		if code != 422 || r["detail"] != tc.want {
			t.Errorf("%s: got %d %v, want %s", tc.name, code, r, tc.want)
		}
	}

	b.must(202, "PUT", "/api/v1/domains/"+apexID+"/certificate", map[string]any{"certificate": good, "private_key": goodKey})
	e.finishJob(acc.ID)
	c, _ = siteDomains(b, siteID)[domain]["certificate"].(map[string]any)
	if c == nil || c["source"] != "uploaded" || c["status"] != "issued" || !strings.Contains(c["issuer"].(string), domain) || c["not_after"] == nil {
		t.Fatalf("uploaded certificate = %v", c)
	}
	// The key is stored encrypted, never as PEM, and never returned.
	row, err := e.q.GetCertificate(context.Background(), uuid.MustParse(apexID))
	if err != nil || len(row.KeyEnc) == 0 || strings.Contains(string(row.KeyEnc), "PRIVATE KEY") {
		t.Fatalf("stored key: %v", err)
	}
	if _, ok := c["private_key"]; ok {
		t.Fatal("private key returned")
	}

	// Removing the upload goes back to no certificate row; a second remove is 404.
	b.must(202, "DELETE", "/api/v1/domains/"+apexID+"/certificate", nil)
	e.finishJob(acc.ID)
	if c := siteDomains(b, siteID)[domain]["certificate"]; c != nil {
		t.Fatalf("after remove: %v", c)
	}
	b.must(404, "DELETE", "/api/v1/domains/"+apexID+"/certificate", nil)
}

func TestCertificateNeedsDNS(t *testing.T) {
	// The dev DNS server answers 127.0.0.1, which is not this server's address.
	t.Setenv("ORBIO_SERVER_IPS", "192.0.2.10")
	e := newEnv(t)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	domain := uniqueDomain()
	out := b.must(202, "POST", "/api/v1/accounts/"+acc.ID.String()+"/sites", map[string]any{"domain": domain, "php_version": ""})
	siteID := out["site"].(map[string]any)["id"].(string)
	e.finishJob(acc.ID)
	id := siteDomains(b, siteID)[domain]["id"].(string)
	if code, r := b.do("POST", "/api/v1/domains/"+id+"/certificate", nil); code != 409 || r["detail"] != "dns_not_ready" {
		t.Fatalf("got %d %v", code, r)
	}
	// Nothing was queued: the account is free for the next change.
	b.must(202, "PATCH", "/api/v1/sites/"+siteID, map[string]any{"doc_root": "public_html"})
}
