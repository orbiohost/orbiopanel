package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// WordPress jobs (PLAN P1-D8). Every WordPress action is a job: WP-CLI
// talks to wordpress.org and can take minutes.
const (
	TypeWpInstall = "wordpress:install"
	TypeWpScan    = "wordpress:scan"
	TypeWpUpdate  = "wordpress:update"
	TypeWpLsCache = "wordpress:lscache"
	TypeWpPurge   = "wordpress:purge"

	wpJobTimeout = time.Hour
)

// Database limits, shared with the API's database endpoints.
const (
	MaxDatabasesPerAccount = 100
	MaxDbUsersPerAccount   = 100
)

// DatabaseLimit is the account's limits.databases, capped at the server's.
func DatabaseLimit(a sqlc.HostingAccount) int {
	var lim struct {
		Databases int `json:"databases"`
	}
	if json.Unmarshal(a.Limits, &lim) == nil && lim.Databases > 0 {
		return min(lim.Databases, MaxDatabasesPerAccount)
	}
	return MaxDatabasesPerAccount
}

// WpSecretAAD binds a sealed admin password to its site, so it cannot be
// replayed into another site's job.
func WpSecretAAD(siteID uuid.UUID) string { return "wordpress-install:" + siteID.String() }

// WpInstallJob is what an install needs besides the site.
type WpInstallJob struct {
	Title, Locale string
	// SealedPassword is the admin password, sealed with the keyring
	// (WpSecretAAD): the queue never holds it in the clear.
	SealedPassword []byte
}

// WpComponent and WpScan are the stored result of a WP-CLI read.
type WpComponent struct {
	Name          string `json:"name"`
	Title         string `json:"title"`
	Status        string `json:"status"`
	Version       string `json:"version"`
	UpdateVersion string `json:"update_version,omitempty"`
}

// WpScan is wordpress_installs.last_scan.
type WpScan struct {
	UpdateVersion string        `json:"update_version,omitempty"`
	Plugins       []WpComponent `json:"plugins"`
	Themes        []WpComponent `json:"themes"`
	LscacheActive bool          `json:"lscache_active"`
}

func scanOf(st *agentv1.WpState) []byte {
	conv := func(in []*agentv1.WpComponent) []WpComponent {
		out := make([]WpComponent, 0, len(in))
		for _, c := range in {
			out = append(out, WpComponent{Name: c.GetName(), Title: c.GetTitle(), Status: c.GetStatus(), Version: c.GetVersion(), UpdateVersion: c.GetUpdateVersion()})
		}
		return out
	}
	b, _ := json.Marshal(WpScan{
		UpdateVersion: st.GetUpdateVersion(), Plugins: conv(st.GetPlugins()), Themes: conv(st.GetThemes()),
		LscacheActive: st.GetLscacheActive(),
	})
	return b
}

// EnqueueWpInstall queues an install into a site.
func (c *Client) EnqueueWpInstall(ctx context.Context, owner, accountID, siteID uuid.UUID, in WpInstallJob) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeWpInstall, jobPayload{AccountID: accountID, SiteID: siteID, Wp: &wpPayload{
		Title: in.Title, Locale: in.Locale, Sealed: in.SealedPassword,
	}}, wpJobTimeout)
}

// EnqueueWpScan queues a fresh read of a site's WordPress.
func (c *Client) EnqueueWpScan(ctx context.Context, owner, accountID, siteID uuid.UUID) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeWpScan, jobPayload{AccountID: accountID, SiteID: siteID}, wpJobTimeout)
}

// EnqueueWpUpdate queues updates of core and the named plugins and themes.
func (c *Client) EnqueueWpUpdate(ctx context.Context, owner, accountID, siteID uuid.UUID, core bool, plugins, themes []string) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeWpUpdate, jobPayload{AccountID: accountID, SiteID: siteID, Wp: &wpPayload{
		Core: core, Plugins: plugins, Themes: themes,
	}}, wpJobTimeout)
}

// EnqueueWpLsCache queues turning LiteSpeed Cache on or off.
func (c *Client) EnqueueWpLsCache(ctx context.Context, owner, accountID, siteID uuid.UUID, enabled bool) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeWpLsCache, jobPayload{AccountID: accountID, SiteID: siteID, Wp: &wpPayload{Enabled: enabled}}, wpJobTimeout)
}

// EnqueueWpPurge queues purging a site's page cache.
func (c *Client) EnqueueWpPurge(ctx context.Context, owner, accountID, siteID uuid.UUID) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeWpPurge, jobPayload{AccountID: accountID, SiteID: siteID}, wpJobTimeout)
}

// wpPayload is the WordPress part of a job payload.
type wpPayload struct {
	Title   string   `json:"title,omitempty"`
	Locale  string   `json:"locale,omitempty"`
	Sealed  []byte   `json:"sealed,omitempty"`
	Core    bool     `json:"core,omitempty"`
	Plugins []string `json:"plugins,omitempty"`
	Themes  []string `json:"themes,omitempty"`
	Enabled bool     `json:"enabled,omitempty"`
}

// wpTarget is a loaded WordPress job target.
type wpTarget struct {
	site    sqlc.Site
	account sqlc.HostingAccount
	inst    sqlc.WordpressInstall
	domain  string
}

func (t wpTarget) agentSite() (agentclient.WpSite, error) {
	if t.site.PhpVersion == nil {
		return agentclient.WpSite{}, errors.New("the site no longer runs PHP")
	}
	return agentclient.WpSite{SiteID: t.site.ID.String(), DocRoot: t.inst.Path, PHPVersion: *t.site.PhpVersion}, nil
}

func (w *Worker) loadWp(ctx context.Context, accountID, siteID uuid.UUID) (wpTarget, error) {
	var t wpTarget
	site, err := w.Q.GetSite(ctx, siteID)
	if err != nil || site.AccountID != accountID {
		return t, errors.New("the site no longer exists")
	}
	if site.Status == "deleting" {
		return t, errors.New("the site is being deleted")
	}
	a, err := w.Q.GetHostingAccount(ctx, accountID)
	if err != nil {
		return t, errors.New("the hosting account no longer exists")
	}
	if a.Status == AccountSuspended || a.Status == AccountDeleting || a.DesiredStatus != DesireActive {
		return t, fmt.Errorf("the hosting account is %s", a.Status)
	}
	inst, err := w.Q.GetWordpressInstallForSite(ctx, siteID)
	if err != nil {
		return t, errors.New("WordPress is not installed on this site")
	}
	t = wpTarget{site: site, account: a, inst: inst}
	if ds, err := w.Q.ListDomainsForSite(ctx, siteID); err == nil && len(ds) > 0 {
		t.domain = ds[0].Name // primary first
	}
	return t, nil
}

// wpJob runs every WordPress job type.
func (w *Worker) wpJob(ctx context.Context, t *asynq.Task) error {
	ctx, job, p, rec, err := w.begin(ctx, t)
	if err != nil {
		return err
	}
	if p.Wp == nil {
		p.Wp = &wpPayload{}
	}
	tg, err := w.loadWp(ctx, p.AccountID, p.SiteID)
	var what string
	if err == nil {
		switch t.Type() {
		case TypeWpInstall:
			what, err = "WordPress install", w.runWpInstall(ctx, rec, tg, p.Wp)
		case TypeWpScan:
			what, err = "WordPress check", w.runWpScan(ctx, rec, tg)
		case TypeWpUpdate:
			what, err = "WordPress update", w.runWpUpdate(ctx, rec, tg, p.Wp)
		case TypeWpLsCache:
			what, err = "LiteSpeed Cache change", w.runWpLsCache(ctx, rec, tg, p.Wp.Enabled)
		case TypeWpPurge:
			what, err = "Cache purge", w.runWpPurge(ctx, rec, tg)
		default:
			err = fmt.Errorf("unknown job type %s", t.Type())
		}
	}
	if what == "" {
		what = "WordPress task"
	}
	rec.Finish(ctx, err)

	site := tg.domain
	if site == "" {
		site = "a site"
	}
	title, result := what+" on "+site+" finished", audit.Success
	if err != nil {
		title, result = what+" on "+site+" failed", audit.Error
	}
	link := "/wordpress?site=" + p.SiteID.String()
	_ = w.Q.CreateNotification(context.WithoutCancel(ctx), sqlc.CreateNotificationParams{
		UserID: job.OwnerID, Kind: "job", Title: title, Link: &link,
	})
	meta := map[string]any{"job_id": job.ID.String(), "kind": t.Type()}
	if err != nil {
		meta["error"] = err.Error()
	}
	switch t.Type() {
	case TypeWpUpdate:
		meta["core"], meta["plugins"], meta["themes"] = p.Wp.Core, p.Wp.Plugins, p.Wp.Themes
	case TypeWpLsCache:
		meta["enabled"] = p.Wp.Enabled
	}
	_ = w.Audit.Write(context.WithoutCancel(ctx), audit.Entry{
		Action: "wp." + t.Type()[len("wordpress:"):] + ".finish", TargetType: "site", TargetID: p.SiteID.String(),
		Result: result, Metadata: meta,
	})
	return nil
}

// wpResultError turns WP-CLI failing into the job's error; the message
// goes to the log, which the user sees.
func wpResultError(ctx context.Context, rec *Recorder, step, msg string) error {
	if msg == "" {
		msg = "WP-CLI failed"
	}
	if step != "" {
		rec.Log(ctx, "error", "✗ %s: %s", step, msg)
		return fmt.Errorf("WP-CLI failed at %s: %s", step, msg)
	}
	rec.Log(ctx, "error", "✗ %s", msg)
	return fmt.Errorf("WP-CLI failed: %s", msg)
}

// siteURL is the address WordPress is installed at: https when the primary
// domain has a certificate, http otherwise (Settings → General can change
// it later).
func (w *Worker) siteURL(ctx context.Context, siteID uuid.UUID) (string, error) {
	ds, err := w.Q.ListDomainsForSite(ctx, siteID)
	if err != nil || len(ds) == 0 {
		return "", errors.New("the site has no domain")
	}
	d := ds[0]
	if c, err := w.Q.GetCertificate(ctx, d.ID); err == nil && (c.Status == "issued" || c.Status == "expiring") {
		return "https://" + d.Name, nil
	}
	return "http://" + d.Name, nil
}

func (w *Worker) runWpInstall(ctx context.Context, rec *Recorder, t wpTarget, p *wpPayload) (err error) {
	inst := t.inst
	defer func() {
		if err != nil {
			msg := err.Error()
			_ = w.Q.FailWordpressInstall(context.WithoutCancel(ctx), sqlc.FailWordpressInstallParams{ID: inst.ID, LastError: &msg})
		}
	}()
	if inst.Status != "installing" {
		return errors.New("this install is not waiting to run")
	}
	pw, err := w.Keys.Open(p.Sealed, WpSecretAAD(t.site.ID))
	if err != nil {
		return errors.New("the install request could not be read; start it again")
	}
	site, err := t.agentSite()
	if err != nil {
		return err
	}
	url, err := w.siteURL(ctx, t.site.ID)
	if err != nil {
		return err
	}

	rec.Log(ctx, "info", "Creating a database for WordPress")
	rec.Progress(ctx, 5)
	db, user, dbPass, err := w.createWpDatabase(ctx, t.account)
	if err != nil {
		return err
	}
	_ = w.Q.SetWordpressDatabase(ctx, sqlc.SetWordpressDatabaseParams{ID: inst.ID, DatabaseID: &db.ID, DbUserID: &user.ID})
	rec.Log(ctx, "info", "✓ Database %s and user %s", db.Name, user.Name)

	rec.Log(ctx, "info", "Downloading WordPress, verifying its checksums and installing it at %s", url)
	rec.Log(ctx, "info", "Then installing LiteSpeed Cache from wordpress.org. This takes a minute or two.")
	rec.Progress(ctx, 15)
	res, err := w.Agent.WpInstall(ctx, agentAccount(t.account), site, agentclient.WpInstallParams{
		URL: url, Title: p.Title, AdminUser: inst.AdminUser, AdminEmail: inst.AdminEmail,
		AdminPassword: string(pw), Locale: p.Locale,
		DbName: db.Name, DbUser: user.Name, DbPassword: dbPass,
	})
	if err == nil && !res.GetOk() {
		err = wpResultError(ctx, rec, res.GetFailedStep(), res.GetError())
	} else if err != nil {
		err = agentFailure(err)
	}
	if err != nil {
		// The agent emptied the document root; the database goes too.
		w.dropWpDatabase(context.WithoutCancel(ctx), rec, t.account, db, user)
		return err
	}
	st := res.GetState()
	if err := w.Q.FinishWordpressInstall(ctx, sqlc.FinishWordpressInstallParams{
		ID: inst.ID, Version: st.GetVersion(), LscacheEnabled: st.GetLscacheEnabled(), LastScan: scanOf(st),
	}); err != nil {
		return err
	}
	rec.Log(ctx, "info", "✓ WordPress %s installed; LiteSpeed Cache is on", st.GetVersion())
	rec.Log(ctx, "info", "Sign in at %s/wp-admin as %s", url, inst.AdminUser)
	return nil
}

// createWpDatabase makes a new database and user, user granted ALL on it,
// counted against the account's limits like any other.
func (w *Worker) createWpDatabase(ctx context.Context, a sqlc.HostingAccount) (db sqlc.CustomerDatabase, user sqlc.CustomerDbUser, pass string, err error) {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	short := "wp_" + hex.EncodeToString(b)
	ag := agentAccount(a)
	var madeDB, madeUser bool
	err = pgx.BeginFunc(ctx, w.Pool, func(tx pgx.Tx) error {
		q := w.Q.WithTx(tx)
		if _, err := q.LockHostingAccount(ctx, a.ID); err != nil {
			return err
		}
		if n, err := q.CountCustomerDatabases(ctx, a.ID); err != nil {
			return err
		} else if int(n) >= DatabaseLimit(a) {
			return errors.New("the account has reached its database limit")
		}
		if n, err := q.CountCustomerDbUsers(ctx, a.ID); err != nil {
			return err
		} else if int(n) >= MaxDbUsersPerAccount {
			return errors.New("the account has reached its database user limit")
		}
		var err error
		if db, err = q.CreateCustomerDatabase(ctx, sqlc.CreateCustomerDatabaseParams{AccountID: a.ID, Name: a.Name + "_" + short}); err != nil {
			return err
		}
		if user, err = q.CreateCustomerDbUser(ctx, sqlc.CreateCustomerDbUserParams{AccountID: a.ID, Name: a.Name + "_" + short}); err != nil {
			return err
		}
		if err := q.UpsertCustomerDbGrant(ctx, sqlc.UpsertCustomerDbGrantParams{DbID: db.ID, DbUserID: user.ID, Privileges: "all"}); err != nil {
			return err
		}
		if _, err := w.Agent.CreateDatabase(ctx, ag, short); err != nil {
			return agentFailure(err)
		}
		madeDB = true
		if _, pass, err = w.Agent.CreateDbUser(ctx, ag, short); err != nil {
			return agentFailure(err)
		}
		madeUser = true
		if err := w.Agent.SetDbAccess(ctx, ag, short, short, agentclient.DbAccessAll); err != nil {
			return agentFailure(err)
		}
		return nil
	})
	if err != nil {
		cctx := context.WithoutCancel(ctx)
		if madeUser {
			_ = w.Agent.DropDbUser(cctx, ag, short)
		}
		if madeDB {
			_ = w.Agent.DropDatabase(cctx, ag, short)
		}
		return db, user, "", err
	}
	return db, user, pass, nil
}

// dropWpDatabase removes what createWpDatabase made, after a failed install.
func (w *Worker) dropWpDatabase(ctx context.Context, rec *Recorder, a sqlc.HostingAccount, db sqlc.CustomerDatabase, user sqlc.CustomerDbUser) {
	ag := agentAccount(a)
	err := w.Agent.DropDbUser(ctx, ag, shortName(a, user.Name))
	if err == nil || agentclient.ErrorCode(err) == "db_user_not_found" {
		_ = w.Q.DeleteCustomerDbUser(ctx, user.ID)
	}
	err2 := w.Agent.DropDatabase(ctx, ag, shortName(a, db.Name))
	if err2 == nil || agentclient.ErrorCode(err2) == "db_not_found" {
		_ = w.Q.DeleteCustomerDatabase(ctx, db.ID)
	}
	if err != nil || err2 != nil {
		rec.Log(ctx, "warn", "Could not remove the new database %s; delete it on the Databases page", db.Name)
	} else {
		rec.Log(ctx, "info", "Removed the new database %s", db.Name)
	}
}

func (w *Worker) requireActive(t wpTarget) error {
	if t.inst.Status != "active" {
		return errors.New("WordPress is not installed on this site")
	}
	return nil
}

func (w *Worker) saveScan(ctx context.Context, t wpTarget, st *agentv1.WpState) error {
	return w.Q.SetWordpressScan(ctx, sqlc.SetWordpressScanParams{
		ID: t.inst.ID, Version: st.GetVersion(), LscacheEnabled: st.GetLscacheEnabled(), LastScan: scanOf(st),
	})
}

func (w *Worker) runWpScan(ctx context.Context, rec *Recorder, t wpTarget) error {
	if err := w.requireActive(t); err != nil {
		return err
	}
	site, err := t.agentSite()
	if err != nil {
		return err
	}
	rec.Log(ctx, "info", "Reading versions, plugins and themes, and checking wordpress.org for updates")
	rec.Progress(ctx, 20)
	res, err := w.Agent.WpList(ctx, agentAccount(t.account), site)
	if err != nil {
		return agentFailure(err)
	}
	if !res.GetOk() {
		return wpResultError(ctx, rec, "", res.GetError())
	}
	st := res.GetState()
	if err := w.saveScan(ctx, t, st); err != nil {
		return err
	}
	updates := 0
	for _, c := range slices.Concat(st.GetPlugins(), st.GetThemes()) {
		if c.GetUpdateVersion() != "" {
			updates++
		}
	}
	if st.GetUpdateVersion() != "" {
		updates++
	}
	rec.Log(ctx, "info", "✓ WordPress %s, %d plugins, %d themes, %d updates available",
		st.GetVersion(), len(st.GetPlugins()), len(st.GetThemes()), updates)
	return nil
}

func (w *Worker) runWpUpdate(ctx context.Context, rec *Recorder, t wpTarget, p *wpPayload) error {
	if err := w.requireActive(t); err != nil {
		return err
	}
	site, err := t.agentSite()
	if err != nil {
		return err
	}
	if p.Core {
		rec.Log(ctx, "info", "Updating WordPress core")
	}
	if len(p.Plugins) > 0 {
		rec.Log(ctx, "info", "Updating plugins: %s", joinMax(p.Plugins))
	}
	if len(p.Themes) > 0 {
		rec.Log(ctx, "info", "Updating themes: %s", joinMax(p.Themes))
	}
	rec.Progress(ctx, 15)
	res, err := w.Agent.WpUpdate(ctx, agentAccount(t.account), site, p.Core, p.Plugins, p.Themes)
	if err != nil {
		return agentFailure(err)
	}
	if st := res.GetState(); st != nil {
		_ = w.saveScan(ctx, t, st)
	}
	if !res.GetOk() {
		return wpResultError(ctx, rec, res.GetFailedStep(), res.GetError())
	}
	rec.Log(ctx, "info", "✓ Updated; core files verify against wordpress.org checksums (WordPress %s)", res.GetState().GetVersion())
	return nil
}

func joinMax(s []string) string {
	out := ""
	for i, v := range s {
		if i == 10 {
			return out + fmt.Sprintf(" and %d more", len(s)-10)
		}
		if i > 0 {
			out += ", "
		}
		out += v
	}
	return out
}

func (w *Worker) runWpLsCache(ctx context.Context, rec *Recorder, t wpTarget, enabled bool) error {
	if err := w.requireActive(t); err != nil {
		return err
	}
	site, err := t.agentSite()
	if err != nil {
		return err
	}
	action := agentclient.WpCacheDisable
	if enabled {
		action = agentclient.WpCacheEnable
		rec.Log(ctx, "info", "Turning LiteSpeed Cache on (installing the plugin if it is missing)")
	} else {
		rec.Log(ctx, "info", "Turning LiteSpeed Cache off and clearing the cache")
	}
	rec.Progress(ctx, 20)
	res, err := w.Agent.WpLsCache(ctx, agentAccount(t.account), site, action)
	if err != nil {
		return agentFailure(err)
	}
	if !res.GetOk() {
		return wpResultError(ctx, rec, "", res.GetError())
	}
	if err := w.Q.SetWordpressLsCache(ctx, sqlc.SetWordpressLsCacheParams{ID: t.inst.ID, LscacheEnabled: res.GetLscacheEnabled()}); err != nil {
		return err
	}
	if res.GetLscacheEnabled() {
		rec.Log(ctx, "info", "✓ LiteSpeed Cache is on")
	} else {
		rec.Log(ctx, "info", "✓ LiteSpeed Cache is off")
	}
	return nil
}

func (w *Worker) runWpPurge(ctx context.Context, rec *Recorder, t wpTarget) error {
	if err := w.requireActive(t); err != nil {
		return err
	}
	site, err := t.agentSite()
	if err != nil {
		return err
	}
	rec.Log(ctx, "info", "Purging the page cache")
	rec.Progress(ctx, 30)
	res, err := w.Agent.WpLsCache(ctx, agentAccount(t.account), site, agentclient.WpCachePurge)
	if err != nil {
		return agentFailure(err)
	}
	if !res.GetOk() {
		return wpResultError(ctx, rec, "", res.GetError())
	}
	rec.Log(ctx, "info", "✓ Cache purged")
	return nil
}
