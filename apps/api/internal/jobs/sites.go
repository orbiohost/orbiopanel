package jobs

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/dnscheck"
)

// Site statuses (sites.status).
const (
	SiteProvisioning = "provisioning"
	SiteActive       = "active"
	SiteDeleting     = "deleting"
	SiteError        = "error"
)

// vhosts is the account's sites as the agent wants them: every site that is
// not being deleted, with its domains.
func (w *Worker) vhosts(ctx context.Context, a sqlc.HostingAccount) ([]*agentv1.Vhost, error) {
	rows, err := w.Q.ListVhostRows(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	return buildVhosts(rows), nil
}

// buildVhosts groups rows (ordered by site) into vhosts.
func buildVhosts(rows []sqlc.ListVhostRowsRow) []*agentv1.Vhost {
	var out []*agentv1.Vhost
	var cur *agentv1.Vhost
	for _, r := range rows {
		id := r.SiteID.String()
		if cur == nil || cur.GetId() != id {
			cur = &agentv1.Vhost{Id: id, DocRoot: r.DocRoot}
			if r.PhpVersion != nil {
				cur.PhpVersion = *r.PhpVersion
			}
			out = append(out, cur)
		}
		cur.Domains = append(cur.Domains, r.Name)
	}
	return out
}

// finishSites runs after the account's config was applied: pending sites
// become active, deleted ones are removed, and new domains get a DNS check.
func (w *Worker) finishSites(ctx context.Context, rec *Recorder, a sqlc.HostingAccount) error {
	if err := w.Q.ActivateSites(ctx, a.ID); err != nil {
		return err
	}
	if err := w.Q.DeleteRemovedSites(ctx, a.ID); err != nil {
		return err
	}
	domains, err := w.Q.ListUncheckedDomains(ctx, a.ID)
	if err != nil {
		return err
	}
	for _, d := range domains {
		w.checkDomain(ctx, rec, d.ID, d.Name)
	}
	// Domains whose DNS points here get an HTTPS certificate.
	requested, err := w.Q.RequestACMECertificates(ctx, a.ID)
	if err != nil {
		return err
	}
	if len(requested) > 0 {
		rec.Log(ctx, "info", "Requesting HTTPS certificates for %d domain(s)", len(requested))
	}
	return nil
}

// certWait is how long an apply job waits for new certificates.
const certWait = 45 * time.Second

// checkDomain looks up one domain, stores the result and logs it. A DNS
// problem is the customer's to fix, so it never fails the job.
func (w *Worker) checkDomain(ctx context.Context, rec *Recorder, id uuid.UUID, name string) {
	res := dnscheck.Check(ctx, w.resolver(), name, w.ServerIPs)
	b, err := json.Marshal(res)
	if err == nil {
		err = w.Q.SetDomainDNSCheck(ctx, sqlc.SetDomainDNSCheckParams{ID: id, DnsCheck: b})
	}
	if err != nil {
		rec.Log(ctx, "warn", "Could not save the DNS check for %s", name)
		return
	}
	found := strings.Join(slices.Concat(res.A, res.AAAA), ", ")
	switch res.Status {
	case dnscheck.OK:
		rec.Log(ctx, "info", "✓ DNS for %s points to this server (%s)", name, found)
	case dnscheck.Mismatch:
		rec.Log(ctx, "warn", "DNS for %s points to %s; set it to %s", name, found, strings.Join(res.Expected, ", "))
	case dnscheck.Missing:
		rec.Log(ctx, "warn", "%s has no A or AAAA records yet", name)
	case dnscheck.Unconfigured:
		rec.Log(ctx, "info", "DNS for %s points to %s (this server's public addresses are not configured, so it was not compared)", name, found)
	default:
		rec.Log(ctx, "warn", "DNS lookup for %s failed (%s); check again later", name, res.Error)
	}
}
