package jobs

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/certs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/crypto"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

func TestNextCertState(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ptr := func(s string) *string { return &s }
	tp := func(t time.Time) *time.Time { return &t }
	leaf := func(notAfter time.Time) *x509.Certificate {
		return &x509.Certificate{NotBefore: notAfter.Add(-90 * 24 * time.Hour), NotAfter: notAfter, Issuer: pkix.Name{CommonName: "Pebble Intermediate CA"}}
	}
	probeErr := errors.New("remote error: tls: internal error")

	for _, tc := range []struct {
		name         string
		c            sqlc.Certificate
		leaf         *x509.Certificate
		err          error
		status       string
		notified     *string
		lastErrMatch string
	}{
		{name: "new acme, nothing served", c: sqlc.Certificate{Source: certs.SourceACME, RequestedAt: now.Add(-time.Minute)}, err: probeErr, status: certs.Pending},
		{name: "acme too slow", c: sqlc.Certificate{Source: certs.SourceACME, RequestedAt: now.Add(-16 * time.Minute)}, err: probeErr, status: certs.Failed, lastErrMatch: "15 minutes"},
		{name: "acme issued", c: sqlc.Certificate{Source: certs.SourceACME, RequestedAt: now.Add(-time.Minute)}, leaf: leaf(now.Add(60 * 24 * time.Hour)), status: certs.Issued},
		{name: "issued clears notified", c: sqlc.Certificate{Source: certs.SourceACME, Notified: ptr(certs.Failed)}, leaf: leaf(now.Add(60 * 24 * time.Hour)), status: certs.Issued},
		{name: "expiring keeps notified", c: sqlc.Certificate{Source: certs.SourceACME, Notified: ptr(certs.Expiring)}, leaf: leaf(now.Add(5 * 24 * time.Hour)), status: certs.Expiring, notified: ptr(certs.Expiring)},
		{name: "expired", c: sqlc.Certificate{Source: certs.SourceACME}, leaf: leaf(now.Add(-time.Hour)), status: certs.Expired},
		{name: "known dates, probe failed", c: sqlc.Certificate{Source: certs.SourceUploaded, NotAfter: tp(now.Add(30 * 24 * time.Hour)), Issuer: ptr("Example CA")}, err: probeErr, status: certs.Issued, lastErrMatch: "tls: internal error"},
		{name: "known dates, other cert served", c: sqlc.Certificate{Source: certs.SourceUploaded, NotAfter: tp(now.Add(30 * 24 * time.Hour))}, status: certs.Issued, lastErrMatch: "presented a different one"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := nextCertState(tc.c, tc.leaf, tc.err, now)
			if got.status != tc.status {
				t.Fatalf("status = %s, want %s", got.status, tc.status)
			}
			if (got.notified == nil) != (tc.notified == nil) || (got.notified != nil && *got.notified != *tc.notified) {
				t.Fatalf("notified = %v, want %v", got.notified, tc.notified)
			}
			switch {
			case tc.lastErrMatch == "" && got.lastErr != nil:
				t.Fatalf("lastErr = %q", *got.lastErr)
			case tc.lastErrMatch != "" && (got.lastErr == nil || !strings.Contains(*got.lastErr, tc.lastErrMatch)):
				t.Fatalf("lastErr = %v, want it to mention %q", got.lastErr, tc.lastErrMatch)
			}
			if tc.leaf != nil && (got.info == nil || got.info.Issuer == "" || !got.info.NotAfter.Equal(tc.leaf.NotAfter)) {
				t.Fatalf("info = %+v", got.info)
			}
		})
	}
}

func TestCertNotice(t *testing.T) {
	for _, s := range []string{certs.Failed, certs.Expiring, certs.Expired} {
		if title, body, ok := certNotice(s, "a.example"); !ok || title == "" || !strings.Contains(body, "a.example") {
			t.Errorf("%s: %q %q %v", s, title, body, ok)
		}
	}
	for _, s := range []string{certs.Pending, certs.Issued} {
		if _, _, ok := certNotice(s, "a.example"); ok {
			t.Errorf("%s notifies", s)
		}
	}
}

func TestEdgeHosts(t *testing.T) {
	line, _ := crypto.GenerateKeyLine(1)
	keys, err := crypto.ParseKeyring([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	acme, up := certs.SourceACME, certs.SourceUploaded
	pem := "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----\n"
	upID := uuid.New()
	sealed, err := keys.Seal([]byte("KEY"), certs.KeyAAD(upID.String()))
	if err != nil {
		t.Fatal(err)
	}
	w := &Worker{Keys: keys}
	rows := []sqlc.ListEdgeHostsRow{
		{DomainID: uuid.New(), Name: "a.example", PrimaryName: "a.example", RedirectToPrimary: false, ContainerPort: 30001, CertSource: &acme},
		{DomainID: uuid.New(), Name: "www.a.example", PrimaryName: "a.example", RedirectToPrimary: true, ContainerPort: 30001},
		// A stale flag on the primary itself must not make it redirect to itself.
		{DomainID: uuid.New(), Name: "b.example", PrimaryName: "b.example", RedirectToPrimary: true, ContainerPort: 30002, Suspended: true},
		{DomainID: upID, Name: "c.example", PrimaryName: "c.example", ContainerPort: 30003, CertSource: &up, CertPem: &pem, KeyEnc: sealed},
	}
	got, err := w.edgeHosts(rows)
	if err != nil {
		t.Fatal(err)
	}
	want := []*agentv1.EdgeHost{
		{Name: "a.example", UpstreamPort: 30001, Tls: agentv1.EdgeTls_EDGE_TLS_ACME},
		{Name: "www.a.example", UpstreamPort: 30001, RedirectTo: "a.example", Tls: agentv1.EdgeTls_EDGE_TLS_NONE},
		{Name: "b.example", UpstreamPort: 30002, Suspended: true, Tls: agentv1.EdgeTls_EDGE_TLS_NONE},
		{Name: "c.example", UpstreamPort: 30003, Tls: agentv1.EdgeTls_EDGE_TLS_UPLOADED, CertPem: pem, KeyPem: "KEY"},
	}
	for i := range want {
		g, x := got[i], want[i]
		if g.GetName() != x.GetName() || g.GetUpstreamPort() != x.GetUpstreamPort() || g.GetRedirectTo() != x.GetRedirectTo() ||
			g.GetSuspended() != x.GetSuspended() || g.GetTls() != x.GetTls() || g.GetCertPem() != x.GetCertPem() || g.GetKeyPem() != x.GetKeyPem() {
			t.Errorf("host %d = %v, want %v", i, g, x)
		}
	}

	// A key sealed for another domain does not open: rows cannot be swapped.
	rows[3].DomainID = uuid.New()
	if _, err := w.edgeHosts(rows); err == nil {
		t.Fatal("key opened under another domain's AAD")
	}
}
