package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/crypto"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// Phase 3 step 4 (PLAN P3-D9, P3-D10, P3-D12): the server's backup
// destination, the panel-settings manifest in each snapshot, and restoring
// one database from a snapshot's dump.

// BackupDestinationAAD binds the sealed S3 secret key to its row.
const BackupDestinationAAD = "backup_destination"

// BackupDestinationKey names a destination; snapshots record it, so only
// the current destination's snapshots are listed.
func BackupDestinationKey(d sqlc.BackupDestination) string {
	if d.Kind != "s3" {
		return "local"
	}
	k := "s3:" + d.S3Endpoint + "/" + d.S3Bucket
	if d.S3Prefix != "" {
		k += "/" + d.S3Prefix
	}
	return k
}

// OpenBackupDestination loads the destination: its key and, for S3, what
// the agent needs (with the secret opened).
func OpenBackupDestination(ctx context.Context, q *sqlc.Queries, keys *crypto.Keyring) (*agentv1.BackupS3, string, error) {
	d, err := q.GetBackupDestination(ctx)
	if err != nil {
		return nil, "", err
	}
	if d.Kind != "s3" {
		return nil, "local", nil
	}
	secret, err := keys.Open(d.S3SecretSealed, BackupDestinationAAD)
	if err != nil {
		return nil, "", errors.New("the S3 secret key cannot be opened (was the master key changed?)")
	}
	return &agentv1.BackupS3{
		Endpoint: d.S3Endpoint, Bucket: d.S3Bucket, Prefix: d.S3Prefix, Region: d.S3Region,
		AccessKeyId: d.S3AccessKeyID, SecretAccessKey: string(secret), InsecureHttp: d.S3InsecureHttp,
	}, BackupDestinationKey(d), nil
}

// backupRepo is an account's repository at the current destination.
func (w *Worker) backupRepo(ctx context.Context, accountID uuid.UUID) (sqlc.AccountBackup, agentclient.BackupRepo, string, error) {
	b, pw, err := w.backupPassword(ctx, accountID)
	if err != nil {
		return b, agentclient.BackupRepo{}, "", err
	}
	s3, key, err := OpenBackupDestination(ctx, w.Q, w.Keys)
	if err != nil {
		return b, agentclient.BackupRepo{}, "", err
	}
	return b, agentclient.BackupRepo{Password: pw, S3: s3}, key, nil
}

// manifest is what the panel knows about an account, for a person (or a
// later import) to rebuild it from. No secrets: no passwords, no
// environment values, no keys.
type manifest struct {
	Version   int              `json:"version"`
	CreatedAt string           `json:"created_at"`
	Account   manifestAccount  `json:"account"`
	Sites     []manifestSite   `json:"sites"`
	Apps      []manifestApp    `json:"apps"`
	Databases []string         `json:"databases"`
	DBUsers   []manifestDBUser `json:"database_users"`
	Cron      []manifestCron   `json:"cron"`
	DNS       []manifestZone   `json:"dns"`
	Mail      []manifestMail   `json:"mail"`
}

type manifestMail struct {
	Domain    string              `json:"domain"`
	Mailboxes []manifestMailbox   `json:"mailboxes"`
	Aliases   map[string][]string `json:"aliases"`
}

type manifestMailbox struct {
	Name    string `json:"name"`
	QuotaMB int32  `json:"quota_mb"`
	Enabled bool   `json:"enabled"`
}

type manifestAccount struct {
	Name       string          `json:"name"`
	PHPDefault string          `json:"php_default,omitempty"`
	Limits     json.RawMessage `json:"limits,omitempty"`
}

type manifestSite struct {
	DocRoot    string   `json:"doc_root"`
	PHPVersion string   `json:"php_version,omitempty"`
	Primary    string   `json:"primary_domain,omitempty"`
	Domains    []string `json:"domains"`
}

type manifestApp struct {
	Name           string   `json:"name"`
	Runtime        string   `json:"runtime"`
	RuntimeVersion string   `json:"runtime_version"`
	Preset         string   `json:"preset"`
	GitURL         string   `json:"git_url,omitempty"`
	GitBranch      string   `json:"git_branch,omitempty"`
	BuildCmd       string   `json:"build_cmd,omitempty"`
	ReleaseCmd     string   `json:"release_cmd,omitempty"`
	StartCmd       string   `json:"start_cmd,omitempty"`
	HealthPath     string   `json:"health_path,omitempty"`
	Domains        []string `json:"domains"`
	EnvNames       []string `json:"env_names"` // names only; the values are secret
}

type manifestDBUser struct {
	Name   string            `json:"name"`
	Grants map[string]string `json:"grants"`
}

type manifestCron struct {
	Schedule string `json:"schedule"`
	Command  string `json:"command"`
	Enabled  bool   `json:"enabled"`
}

type manifestZone struct {
	Zone    string           `json:"zone"`
	DNSSEC  bool             `json:"dnssec"`
	Records []manifestRecord `json:"records"`
}

type manifestRecord struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Content  string `json:"content"`
	TTL      int32  `json:"ttl"`
	Priority *int32 `json:"priority,omitempty"`
}

// BuildBackupManifest describes the account's panel settings as JSON.
func BuildBackupManifest(ctx context.Context, q *sqlc.Queries, a sqlc.HostingAccount, now time.Time) ([]byte, error) {
	m := manifest{
		Version: 1, CreatedAt: now.UTC().Format(time.RFC3339),
		Account: manifestAccount{Name: a.Name, PHPDefault: a.PhpDefault},
		Sites:   []manifestSite{}, Apps: []manifestApp{}, Databases: []string{},
		DBUsers: []manifestDBUser{}, Cron: []manifestCron{}, DNS: []manifestZone{}, Mail: []manifestMail{},
	}
	if json.Valid(a.Limits) {
		m.Account.Limits = a.Limits
	}
	sites, err := q.ListSites(ctx, sqlc.ListSitesParams{AccountID: &a.ID})
	if err != nil {
		return nil, fmt.Errorf("sites: %w", err)
	}
	for _, s := range sites {
		x := manifestSite{DocRoot: s.Site.DocRoot, Primary: s.PrimaryDomain, Domains: []string{}}
		if s.Site.PhpVersion != nil {
			x.PHPVersion = *s.Site.PhpVersion
		}
		doms, err := q.ListDomainsForSite(ctx, s.Site.ID)
		if err != nil {
			return nil, fmt.Errorf("domains: %w", err)
		}
		for _, d := range doms {
			x.Domains = append(x.Domains, d.Name)
		}
		m.Sites = append(m.Sites, x)
	}
	apps, err := q.ListApps(ctx, a.ID)
	if err != nil {
		return nil, fmt.Errorf("apps: %w", err)
	}
	for _, ap := range apps {
		x := manifestApp{
			Name: ap.Name, Runtime: ap.Runtime, RuntimeVersion: ap.RuntimeVersion, Preset: ap.Preset,
			GitURL: ap.GitUrl, GitBranch: ap.GitBranch, BuildCmd: ap.BuildCmd, ReleaseCmd: ap.ReleaseCmd,
			StartCmd: ap.StartCmd, HealthPath: ap.HealthPath, Domains: []string{}, EnvNames: []string{},
		}
		doms, err := q.ListAppDomains(ctx, &ap.ID)
		if err != nil {
			return nil, fmt.Errorf("app domains: %w", err)
		}
		for _, d := range doms {
			x.Domains = append(x.Domains, d.Name)
		}
		env, err := q.ListAppEnv(ctx, ap.ID)
		if err != nil {
			return nil, fmt.Errorf("app env: %w", err)
		}
		for _, v := range env {
			x.EnvNames = append(x.EnvNames, v.Name)
		}
		m.Apps = append(m.Apps, x)
	}
	dbs, err := q.ListCustomerDatabases(ctx, a.ID)
	if err != nil {
		return nil, fmt.Errorf("databases: %w", err)
	}
	for _, d := range dbs {
		m.Databases = append(m.Databases, d.Name)
	}
	users, err := q.ListCustomerDbUsers(ctx, a.ID)
	if err != nil {
		return nil, fmt.Errorf("database users: %w", err)
	}
	grants, err := q.ListCustomerDbGrants(ctx, a.ID)
	if err != nil {
		return nil, fmt.Errorf("grants: %w", err)
	}
	for _, u := range users {
		x := manifestDBUser{Name: u.Name, Grants: map[string]string{}}
		for _, g := range grants {
			if g.DbUserID == u.ID {
				x.Grants[g.DbName] = g.Privileges
			}
		}
		m.DBUsers = append(m.DBUsers, x)
	}
	cron, err := q.ListCronJobs(ctx, a.ID)
	if err != nil {
		return nil, fmt.Errorf("cron: %w", err)
	}
	for _, c := range cron {
		m.Cron = append(m.Cron, manifestCron{Schedule: c.Schedule, Command: c.Command, Enabled: c.Enabled})
	}
	zones, err := q.ListDNSZones(ctx, a.ID)
	if err != nil {
		return nil, fmt.Errorf("dns: %w", err)
	}
	for _, z := range zones {
		x := manifestZone{Zone: z.Name, DNSSEC: z.Dnssec, Records: []manifestRecord{}}
		recs, err := q.ListDNSRecords(ctx, z.ID)
		if err != nil {
			return nil, fmt.Errorf("dns records: %w", err)
		}
		for _, r := range recs {
			x.Records = append(x.Records, manifestRecord{Name: r.Name, Type: r.Type, Content: r.Content, TTL: r.Ttl, Priority: r.Priority})
		}
		m.DNS = append(m.DNS, x)
	}
	domains, err := q.ListMailDomains(ctx, a.ID)
	if err != nil {
		return nil, fmt.Errorf("mail: %w", err)
	}
	for _, d := range domains {
		x := manifestMail{Domain: d.Name, Mailboxes: []manifestMailbox{}, Aliases: map[string][]string{}}
		boxes, err := q.ListMailboxes(ctx, d.ID)
		if err != nil {
			return nil, fmt.Errorf("mailboxes: %w", err)
		}
		for _, b := range boxes {
			x.Mailboxes = append(x.Mailboxes, manifestMailbox{Name: b.Local, QuotaMB: b.QuotaMb, Enabled: b.Enabled})
		}
		aliases, err := q.ListMailAliases(ctx, d.ID)
		if err != nil {
			return nil, fmt.Errorf("mail aliases: %w", err)
		}
		for _, l := range aliases {
			x.Aliases[l.Local] = l.Destinations
		}
		m.Mail = append(m.Mail, x)
	}
	return json.MarshalIndent(m, "", "  ")
}

// runDatabaseRestore restores one database from a snapshot's dump: the
// dump is restored into the staging folder, the database as it is now is
// saved to backups/ in the home, then the dump is loaded over it (tables in
// the dump are replaced; tables made since the snapshot are kept).
func (w *Worker) runDatabaseRestore(ctx context.Context, rec *Recorder, a sqlc.HostingAccount, snap sqlc.BackupSnapshot, repo agentclient.BackupRepo, db string) (string, error) {
	if !slices.Contains(snap.Databases, db) {
		return "", fmt.Errorf("the snapshot has no dump of %s", db)
	}
	dbs, err := w.Q.ListCustomerDatabases(ctx, a.ID)
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(dbs, func(d sqlc.CustomerDatabase) bool { return shortName(a, d.Name) == db }) {
		return "", fmt.Errorf("the database %s no longer exists; create it again first", db)
	}
	ag := agentAccount(a)
	if err := w.Agent.CleanBackupStaging(ctx, ag); err != nil {
		return "", agentFailure(err)
	}
	defer func() { _ = w.Agent.CleanBackupStaging(context.WithoutCancel(ctx), ag) }()
	dump := BackupStaging + "/databases/" + db + ".sql.gz"
	rec.Log(ctx, "info", "Taking the dump of %s out of snapshot %s", db, snap.SnapshotID[:8])
	if _, err := w.Agent.RestoreBackup(ctx, ag, repo, snap.SnapshotID, dump, false, true); err != nil {
		return "", agentFailure(err)
	}
	rec.Progress(ctx, 40)
	safety := fmt.Sprintf("backups/before-restore-%s-%s.sql.gz", db, time.Now().UTC().Format("20060102-150405"))
	rec.Log(ctx, "info", "Saving the database as it is now to %s", safety)
	if _, err := w.Agent.ExportDatabase(ctx, ag, db, safety); err != nil {
		return "", agentFailure(err)
	}
	rec.Progress(ctx, 60)
	rec.Log(ctx, "info", "Loading the dump into %s", db)
	res, err := w.Agent.ImportDatabase(ctx, ag, db, BackupStaging+"/restore/"+dump)
	if err != nil {
		return "", agentFailure(err)
	}
	if !res.GetOk() {
		return "", fmt.Errorf("MariaDB refused the dump: %s (the database before the restore is in %s)", res.GetError(), safety)
	}
	done := fmt.Sprintf("Restored database %s from snapshot %s (%s of SQL); the previous contents are in %s", db, snap.SnapshotID[:8], humanBytes(res.GetBytesRead()), safety)
	rec.Log(ctx, "info", "✓ %s", done)
	return done, nil
}

// runMailboxRestore puts a mailbox's mail from a snapshot into a new folder
// of the mailbox.
func (w *Worker) runMailboxRestore(ctx context.Context, rec *Recorder, a sqlc.HostingAccount, snap sqlc.BackupSnapshot, repo agentclient.BackupRepo, id uuid.UUID) (string, error) {
	m, err := w.Q.GetMailbox(ctx, id)
	if err != nil {
		return "", errors.New("the mailbox no longer exists")
	}
	d, err := w.Q.GetMailDomain(ctx, m.DomainID)
	if err != nil || d.AccountID != a.ID {
		return "", errors.New("the mailbox no longer exists")
	}
	addr := m.Local + "@" + d.Name
	rec.Log(ctx, "info", "Restoring the mail of %s from snapshot %s", addr, snap.SnapshotID[:8])
	rec.Progress(ctx, 10)
	res, err := w.Agent.RestoreMailbox(ctx, agentAccount(a), repo, snap.SnapshotID, d.Name, m.Local)
	if err != nil {
		return "", agentFailure(err)
	}
	done := fmt.Sprintf("Restored %d message(s) of %s into the mail folder %s", res.GetMessages(), addr, res.GetFolder())
	rec.Log(ctx, "info", "✓ %s", done)
	return done, nil
}

// removalRepo is what deleting an account's backups needs: nothing for
// the local folder; for an S3 destination the repository and its password,
// if the account ever had backups.
func (w *Worker) removalRepo(ctx context.Context, accountID uuid.UUID) (agentclient.BackupRepo, error) {
	if w.Keys == nil {
		return agentclient.BackupRepo{}, nil
	}
	s3, _, err := OpenBackupDestination(ctx, w.Q, w.Keys)
	if err != nil || s3 == nil {
		return agentclient.BackupRepo{}, err
	}
	b, err := w.Q.GetAccountBackups(ctx, accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return agentclient.BackupRepo{}, nil
	} else if err != nil {
		return agentclient.BackupRepo{}, err
	}
	pw, err := w.Keys.Open(b.PasswordSealed, BackupAAD(accountID))
	if err != nil {
		return agentclient.BackupRepo{}, errors.New("the backup password cannot be opened (was the master key changed?)")
	}
	return agentclient.BackupRepo{Password: string(pw), S3: s3}, nil
}

// removeBackups deletes the account's backups. A bucket that is gone, or that
// does not let the keys delete, must not keep the account from being deleted:
// what stays there is encrypted with a password that is deleted with the
// account, so it can no longer be read. The log says so.
func (w *Worker) removeBackups(ctx context.Context, rec *Recorder, a sqlc.HostingAccount) error {
	repo, err := w.removalRepo(ctx, a.ID)
	if err != nil {
		return err
	}
	ag := agentAccount(a)
	removed, err := w.Agent.RemoveBackups(ctx, ag, repo)
	if err != nil && repo.S3 != nil {
		switch code := agentclient.ErrorCode(err); code {
		case "backup_destination_failed", "backup_failed":
			rec.Log(ctx, "warn", "The account's snapshots in the bucket %s could not be removed (%s). They stay there, encrypted; their password is deleted with the account.", repo.S3.GetBucket(), code)
			removed, err = w.Agent.RemoveBackups(ctx, ag, agentclient.BackupRepo{}) // the local folder
		}
	}
	if err != nil {
		return agentFailure(err)
	}
	if removed {
		rec.Log(ctx, "info", "✓ Backups removed")
	}
	return nil
}
