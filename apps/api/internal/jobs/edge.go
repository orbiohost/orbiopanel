package jobs

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/certs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// TypeCertCheck compares every certificate with what the edge serves. It is
// scheduled (CertCheckEvery) and has no job row.
const TypeCertCheck = "system:cert_check"

// CertCheckEvery is how often certificates are checked in the background.
const CertCheckEvery = 10 * time.Minute

// errEdgeOff marks an agent without an edge configured: sites are then
// reachable only on their container ports, which is not an error.
var errEdgeOff = errors.New("edge_disabled")

// applyEdge sends the complete list of hosts (every account) to the agent.
// A Postgres advisory lock makes concurrent applies take turns, and each
// reads the host list only once it holds the lock, so the last one to run
// always sends the newest state.
func (w *Worker) applyEdge(ctx context.Context, rec *Recorder) error {
	conn, err := w.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	q := sqlc.New(conn)
	if err := q.LockEdge(ctx); err != nil {
		return err
	}
	defer func() { _ = q.UnlockEdge(context.WithoutCancel(ctx)) }()

	rows, err := q.ListEdgeHosts(ctx)
	if err != nil {
		return err
	}
	hosts, err := w.edgeHosts(rows)
	if err != nil {
		return err
	}
	r, err := w.Agent.ApplyEdge(ctx, hosts)
	if agentclient.ErrorCode(err) == "edge_disabled" {
		rec.Log(ctx, "info", "The edge proxy (Caddy) is not configured on this server; sites answer only on their container ports")
		return errEdgeOff
	}
	if err != nil {
		return agentFailure(err)
	}
	if r.GetChanged() {
		rec.Log(ctx, "info", "✓ Edge proxy updated (%d host name(s) on this server)", r.GetHosts())
	} else {
		rec.Log(ctx, "info", "✓ Edge proxy is up to date (%d host name(s) on this server)", r.GetHosts())
	}
	return nil
}

// edgeHosts turns database rows into the agent's host list. Uploaded keys
// are decrypted here, in memory, just for the call.
func (w *Worker) edgeHosts(rows []sqlc.ListEdgeHostsRow) ([]*agentv1.EdgeHost, error) {
	out := make([]*agentv1.EdgeHost, 0, len(rows))
	for _, r := range rows {
		h := &agentv1.EdgeHost{
			Name:         r.Name,
			UpstreamPort: uint32(r.ContainerPort), //nolint:gosec // CHECK constraint keeps it in 30000..59999
			Suspended:    r.Suspended,
			Tls:          agentv1.EdgeTls_EDGE_TLS_NONE,
		}
		if r.RedirectToPrimary && r.PrimaryName != "" && r.PrimaryName != r.Name {
			h.RedirectTo = r.PrimaryName
		}
		switch {
		case r.CertSource == nil:
		case *r.CertSource == certs.SourceACME:
			h.Tls = agentv1.EdgeTls_EDGE_TLS_ACME
		case *r.CertSource == certs.SourceUploaded && r.CertPem != nil && w.Keys != nil:
			key, err := w.Keys.Open(r.KeyEnc, certs.KeyAAD(r.DomainID.String()))
			if err != nil {
				return nil, fmt.Errorf("decrypt the uploaded key of %s: %w", r.Name, err)
			}
			h.Tls = agentv1.EdgeTls_EDGE_TLS_UPLOADED
			h.CertPem, h.KeyPem = *r.CertPem, string(key)
		}
		out = append(out, h)
	}
	return out, nil
}

// probe returns the certificate the edge serves for host.
func (w *Worker) probe(ctx context.Context, host string) (*x509.Certificate, error) {
	if w.Probe != nil {
		return w.Probe(ctx, host)
	}
	return certs.Probe(ctx, w.EdgeTLSAddr, host)
}

// certState is the result of comparing one certificate row with what the
// edge serves.
type certState struct {
	status   string
	info     *certs.Info
	lastErr  *string
	notified *string
}

// nextCertState decides a certificate's new status. leaf is what the edge
// presented (nil if nothing usable, probeErr says why).
func nextCertState(c sqlc.Certificate, leaf *x509.Certificate, probeErr error, now time.Time) certState {
	s := certState{notified: c.Notified}
	str := func(v string) *string { return &v }
	switch {
	case leaf != nil:
		info := certs.InfoOf(leaf)
		s.info, s.status = &info, certs.StatusFor(info.NotBefore, info.NotAfter, now)
	case c.NotAfter != nil:
		// Served before (or uploaded): judge by the dates we know.
		info := certs.Info{NotAfter: *c.NotAfter}
		if c.NotBefore != nil {
			info.NotBefore = *c.NotBefore
		}
		if c.Issuer != nil {
			info.Issuer = *c.Issuer
		}
		s.info, s.status = &info, certs.StatusFor(info.NotBefore, info.NotAfter, now)
		why := "it presented a different one"
		if probeErr != nil {
			why = certs.Clean(probeErr.Error(), 300)
		}
		s.lastErr = str("The server did not present this certificate when checked: " + why)
	case c.Source == certs.SourceACME && now.Sub(c.RequestedAt) >= certs.PendingTimeout:
		s.status = certs.Failed
		s.lastErr = str("No certificate was issued within 15 minutes. Check that the domain's DNS points to this server and that ports 80 and 443 are open; the server keeps trying.")
	default:
		s.status = certs.Pending
	}
	switch s.status {
	case certs.Failed, certs.Expiring, certs.Expired:
	default:
		s.notified = nil // healthy again: the next problem is news
	}
	return s
}

// certNotice is the notification for a status the owner has not heard about.
func certNotice(status, domain string) (title, body string, ok bool) {
	switch status {
	case certs.Failed:
		return "HTTPS certificate not issued", fmt.Sprintf("%s still has no HTTPS certificate. Check its DNS records.", domain), true
	case certs.Expiring:
		return "HTTPS certificate expires soon", fmt.Sprintf("The certificate for %s expires soon and has not been renewed yet.", domain), true
	case certs.Expired:
		return "HTTPS certificate expired", fmt.Sprintf("The certificate for %s has expired; visitors see a warning.", domain), true
	}
	return "", "", false
}

// checkCertificates compares certificates (one account's, or every
// account's if accountID is nil) with what the edge serves, stores the
// result and notifies owners of new problems. With wait > 0 it keeps
// checking pending ones for up to wait, logging to rec.
func (w *Worker) checkCertificates(ctx context.Context, rec *Recorder, accountID *uuid.UUID, wait time.Duration) error {
	rows, err := w.Q.ListCertificatesToCheck(ctx, accountID)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(wait)
	pending := rows
	for round := 0; len(pending) > 0; round++ {
		var still []sqlc.ListCertificatesToCheckRow
		for _, r := range pending {
			leaf, perr := w.probe(ctx, r.Name)
			if r.Certificate.Source == certs.SourceUploaded && leaf != nil && r.Certificate.NotAfter != nil && !leaf.NotAfter.Equal(*r.Certificate.NotAfter) {
				leaf = nil // still serving the old one; judge by the upload's dates
			}
			st := nextCertState(r.Certificate, leaf, perr, time.Now())
			if st.status == certs.Pending && time.Now().Before(deadline) {
				still = append(still, r)
				continue
			}
			w.saveCertState(ctx, rec, r, st)
		}
		if len(still) == 0 || !time.Now().Before(deadline) {
			for _, r := range still {
				w.saveCertState(ctx, rec, r, nextCertState(r.Certificate, nil, nil, time.Now()))
			}
			break
		}
		if round == 0 && rec != nil {
			rec.Log(ctx, "info", "Waiting for %d HTTPS certificate(s) to be issued", len(still))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
		pending = still
	}
	return nil
}

func (w *Worker) saveCertState(ctx context.Context, rec *Recorder, r sqlc.ListCertificatesToCheckRow, st certState) {
	c := r.Certificate
	p := sqlc.SetCertificateStateParams{DomainID: c.DomainID, Status: st.status, LastError: st.lastErr, Notified: st.notified}
	if st.info != nil {
		nb, na := st.info.NotBefore, st.info.NotAfter
		if !nb.IsZero() {
			p.NotBefore = &nb
		}
		p.NotAfter = &na
		if st.info.Issuer != "" {
			iss := st.info.Issuer
			p.Issuer = &iss
		}
	}
	notify := false
	if title, body, ok := certNotice(st.status, r.Name); ok && (c.Notified == nil || *c.Notified != st.status) {
		s := st.status
		p.Notified = &s
		notify = true
		link := "/apps"
		switch {
		case r.SiteID != nil:
			link = "/sites/" + r.SiteID.String()
		case r.AppID != nil:
			link = "/apps/" + r.AppID.String()
		}
		_ = w.Q.CreateNotification(context.WithoutCancel(ctx), sqlc.CreateNotificationParams{
			UserID: r.OwnerID, Kind: "certificate", Title: title, Body: body, Link: &link,
		})
	}
	if err := w.Q.SetCertificateState(ctx, p); err != nil {
		w.Log.Error("cert.save_failed", "domain", r.Name, "err", err)
		return
	}
	if rec == nil {
		if notify {
			w.Log.Info("cert.problem", "domain", r.Name, "status", st.status)
		}
		return
	}
	switch st.status {
	case certs.Issued:
		rec.Log(ctx, "info", "✓ HTTPS for %s: certificate from %s, valid until %s", r.Name, st.info.Issuer, st.info.NotAfter.UTC().Format("2006-01-02"))
	case certs.Expiring:
		rec.Log(ctx, "warn", "The certificate for %s expires on %s", r.Name, st.info.NotAfter.UTC().Format("2006-01-02"))
	case certs.Expired:
		rec.Log(ctx, "warn", "The certificate for %s has expired", r.Name)
	case certs.Failed:
		rec.Log(ctx, "warn", "No HTTPS certificate for %s yet; the server keeps trying", r.Name)
	default:
		rec.Log(ctx, "info", "The HTTPS certificate for %s is still being requested; the panel keeps checking", r.Name)
	}
}

// certCheck is the scheduled background check of every certificate.
func (w *Worker) certCheck(ctx context.Context, _ *asynq.Task) error {
	return w.checkCertificates(ctx, nil, nil, 0)
}
