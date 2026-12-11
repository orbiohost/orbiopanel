package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/crypto"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// Mail (PLAN §17): the panel's rows are the source of truth; the mail
// server's lists are rebuilt from them on every change and every few minutes
// (which repairs a change that failed half-way or a rebuilt server).
const (
	TypeMailSync  = "mail:sync"
	MailSyncEvery = 10 * time.Minute
)

// MailDKIMAAD binds a sealed DKIM key to its domain.
func MailDKIMAAD(domain uuid.UUID) string { return "mail_dkim:" + domain.String() }

// ApplyMail sends the whole state to the agent. Call it inside the
// transaction that changed it, after LockMail, so a refused change is not
// stored.
func ApplyMail(ctx context.Context, q *sqlc.Queries, ag *agentclient.Client, keys *crypto.Keyring) error {
	rows, err := q.MailStateDomains(ctx)
	if err != nil {
		return err
	}
	boxes, err := q.MailStateMailboxes(ctx)
	if err != nil {
		return err
	}
	aliases, err := q.MailStateAliases(ctx)
	if err != nil {
		return err
	}
	out := make([]agentclient.MailDomain, len(rows))
	at := make(map[uuid.UUID]int, len(rows))
	active := make(map[uuid.UUID]bool, len(rows))
	for i, d := range rows {
		at[d.ID], active[d.ID] = i, d.Active
		out[i] = agentclient.MailDomain{Account: agentclient.Account{Name: d.Account, UID: uint32(d.LinuxUid)}, Name: d.Name} //nolint:gosec // CHECK constraint keeps it in 20000..59999
		key, err := keys.Open(d.DkimKeySealed, MailDKIMAAD(d.ID))
		if err != nil {
			// One unreadable key must not stop everybody's mail: this
			// domain's mail goes out unsigned until it is fixed.
			slog.Error("mail.dkim_key", "domain", d.Name, "err", err)
			continue
		}
		out[i].DKIMSelector, out[i].DKIMKey = d.DkimSelector, string(key)
	}
	for _, m := range boxes {
		if i, ok := at[m.DomainID]; ok {
			out[i].Mailboxes = append(out[i].Mailboxes, &agentv1.Mailbox{
				Local: m.Local, PasswordHash: m.PasswordHash, QuotaMb: uint32(m.QuotaMb), Login: m.Enabled && active[m.DomainID], // #nosec G115 -- CHECK 1..1048576
			})
		}
	}
	for _, a := range aliases {
		if i, ok := at[a.DomainID]; ok {
			out[i].Aliases = append(out[i].Aliases, &agentv1.MailAlias{Local: a.Local, Destinations: a.Destinations})
		}
	}
	return ag.MailApply(ctx, out)
}

// applyMail locks and applies the state as it is stored.
func (w *Worker) applyMail(ctx context.Context) error {
	return pgx.BeginFunc(ctx, w.Pool, func(tx pgx.Tx) error {
		q := w.Q.WithTx(tx)
		if err := q.LockMail(ctx); err != nil {
			return err
		}
		return ApplyMail(ctx, q, w.Agent, w.Keys)
	})
}

func (w *Worker) mailSync(ctx context.Context, _ *asynq.Task) error {
	if w.Agent == nil || w.Pool == nil || w.Keys == nil {
		return nil
	}
	if err := w.applyMail(ctx); err != nil && agentclient.ErrorCode(err) != "mail_unavailable" {
		w.Log.Warn("mail.sync", "err", err)
	}
	return nil
}

// accountMail makes the mail server follow a change of an account's state:
// suspended mailboxes cannot sign in, a deleted account's mail is removed.
func (w *Worker) accountMail(ctx context.Context, rec *Recorder, a sqlc.HostingAccount) error {
	n, err := w.Q.CountMailDomains(ctx, a.ID)
	if err != nil {
		return err
	}
	if n == 0 {
		if a.DesiredStatus == DesireDeleted {
			// Its mail domains went earlier; the account's empty folder is
			// still there, unless this server never had mail.
			if err := w.Agent.MailRemoveData(ctx, agentAccount(a), "", ""); err != nil && agentclient.ErrorCode(err) != "mail_unavailable" {
				w.Log.Warn("mail.remove_account", "account", a.Name, "err", err)
			}
		}
		return nil
	}
	if w.Keys == nil {
		return errors.New("the account has mail domains but the keyring is not loaded")
	}
	if err := w.applyMail(ctx); err != nil {
		if a.DesiredStatus == DesireDeleted {
			return agentFailure(err)
		}
		// The regular sync tries again; the rest of the account is fine.
		rec.Log(ctx, "warn", "The mail server could not be updated yet: %s", agentclient.ErrorCode(err))
		return nil
	}
	if a.DesiredStatus != DesireDeleted {
		rec.Log(ctx, "info", "✓ Mail server is up to date (%d domain(s))", n)
		return nil
	}
	if err := w.Agent.MailRemoveData(ctx, agentAccount(a), "", ""); err != nil {
		return agentFailure(err)
	}
	rec.Log(ctx, "info", "✓ Removed %d mail domain(s) and their mail", n)
	return nil
}
