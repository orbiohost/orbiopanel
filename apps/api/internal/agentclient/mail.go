package agentclient

import (
	"context"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// MailDomain is one domain of the mail server's state.
type MailDomain struct {
	Account      Account
	Name         string
	DKIMSelector string
	DKIMKey      string
	Mailboxes    []*agentv1.Mailbox
	Aliases      []*agentv1.MailAlias
}

// MailApply replaces the mail server's lists with domains.
func (c *Client) MailApply(ctx context.Context, domains []MailDomain) error {
	ctx, cancel := c.call(ctx, 2*time.Minute)
	defer cancel()
	in := make([]*agentv1.MailDomain, len(domains))
	for i, d := range domains {
		in[i] = &agentv1.MailDomain{
			Account: d.Account.ref(), Name: d.Name, DkimSelector: d.DKIMSelector, DkimPrivateKey: d.DKIMKey,
			Mailboxes: d.Mailboxes, Aliases: d.Aliases,
		}
	}
	_, err := c.api.MailApply(ctx, &agentv1.MailApplyRequest{Meta: Meta(ctx), Domains: in})
	return err
}

// MailRemoveData deletes the stored mail of a mailbox, of a domain (empty
// local) or of the account (both empty).
func (c *Client) MailRemoveData(ctx context.Context, a Account, domain, local string) error {
	ctx, cancel := c.call(ctx, 5*time.Minute)
	defer cancel()
	_, err := c.api.MailRemoveData(ctx, &agentv1.MailRemoveDataRequest{Meta: Meta(ctx), Account: a.ref(), Domain: domain, Local: local})
	return err
}

// MailUsage reads every mailbox's quota use, by address.
func (c *Client) MailUsage(ctx context.Context) (map[string]*agentv1.MailboxUsage, error) {
	ctx, cancel := c.call(ctx, time.Minute)
	defer cancel()
	r, err := c.api.MailUsage(ctx, &agentv1.MailUsageRequest{Meta: Meta(ctx)})
	if err != nil {
		return nil, err
	}
	out := make(map[string]*agentv1.MailboxUsage, len(r.GetMailboxes()))
	for _, m := range r.GetMailboxes() {
		out[m.GetAddress()] = m
	}
	return out, nil
}

// RestoreMailbox restores a mailbox's mail from a snapshot into a new mail
// folder of that mailbox.
func (c *Client) RestoreMailbox(ctx context.Context, a Account, r BackupRepo, snapshot, domain, local string) (*agentv1.RestoreMailboxResponse, error) {
	ctx, cancel := c.call(ctx, backupTimeout)
	defer cancel()
	return c.api.RestoreMailbox(ctx, &agentv1.RestoreMailboxRequest{Meta: Meta(ctx), Account: a.ref(), Password: r.Password, S3: r.S3, SnapshotId: snapshot, Domain: domain, Local: local})
}
