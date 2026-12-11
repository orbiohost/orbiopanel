package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
)

// WordPress (PLAN P1-D8). The API checks and queues; the worker and the
// agent do the work (jobs/wordpress.go, agent commands/wordpress.go).

var (
	wpUserRe = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,60}$`)
	wpSlugRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
)

type wpBody struct {
	SiteID         uuid.UUID          `json:"site_id"`
	Status         string             `json:"status" enum:"installing,active,failed"`
	Path           string             `json:"path" doc:"Folder WordPress is in, relative to the account home"`
	Version        string             `json:"version"`
	UpdateVersion  string             `json:"update_version" doc:"Newest WordPress version offered; empty when up to date"`
	LscacheEnabled bool               `json:"lscache_enabled"`
	LscacheActive  bool               `json:"lscache_active" doc:"The LiteSpeed Cache plugin is installed and active"`
	AdminUser      string             `json:"admin_user"`
	AdminEmail     string             `json:"admin_email"`
	Plugins        []jobs.WpComponent `json:"plugins"`
	Themes         []jobs.WpComponent `json:"themes"`
	ScannedAt      *time.Time         `json:"scanned_at,omitempty"`
	LastError      string             `json:"last_error,omitempty"`
	DatabaseID     *uuid.UUID         `json:"database_id,omitempty"`
	CreatedAt      time.Time          `json:"created_at"`
	UpdatedAt      time.Time          `json:"updated_at"`
}

func toWpBody(w sqlc.WordpressInstall) *wpBody {
	b := &wpBody{
		SiteID: w.SiteID, Status: w.Status, Path: w.Path, Version: w.Version, LscacheEnabled: w.LscacheEnabled,
		AdminUser: w.AdminUser, AdminEmail: w.AdminEmail, ScannedAt: w.ScannedAt, DatabaseID: w.DatabaseID,
		CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt, Plugins: []jobs.WpComponent{}, Themes: []jobs.WpComponent{},
	}
	if w.LastError != nil {
		b.LastError = *w.LastError
	}
	var scan jobs.WpScan
	if len(w.LastScan) > 0 && json.Unmarshal(w.LastScan, &scan) == nil {
		b.UpdateVersion, b.LscacheActive = scan.UpdateVersion, scan.LscacheActive
		if scan.Plugins != nil {
			b.Plugins = scan.Plugins
		}
		if scan.Themes != nil {
			b.Themes = scan.Themes
		}
	}
	return b
}

// wpBlocker says why WordPress cannot be installed on a site now; "" if it can.
func (s *Server) wpBlocker(ctx context.Context, site sqlc.Site, a sqlc.HostingAccount) string {
	switch {
	case a.Status == jobs.AccountDeleting || a.DesiredStatus == jobs.DesireDeleted:
		return "account_deleting"
	case a.Status == jobs.AccountSuspended || a.DesiredStatus == jobs.DesireSuspended:
		return "account_suspended"
	case site.PhpVersion == nil:
		return "wp_needs_php"
	case site.Status != "active":
		return "site_not_active"
	}
	if n, err := s.Q.CountDomainsForSite(ctx, site.ID); err != nil || n == 0 {
		return "wp_needs_domain"
	}
	if n, err := s.Q.CountCustomerDatabases(ctx, a.ID); err != nil || int(n) >= databaseLimit(a) {
		return "db_limit_reached"
	}
	return ""
}

// newAdminPassword is 24 characters from [A-Za-z0-9] (about 143 bits).
func newAdminPassword() string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	out := make([]byte, 24)
	for i := range out {
		out[i] = alphabet[randIntn(len(alphabet))]
	}
	return string(out)
}

func randIntn(n int) int {
	var b [1]byte
	for {
		_, _ = rand.Read(b[:])
		// Reject the top of the byte range so every letter is equally likely.
		if int(b[0]) < 256-256%n {
			return int(b[0]) % n
		}
	}
}

func (s *Server) auditWp(ctx context.Context, a sqlc.HostingAccount, action string, site uuid.UUID, meta map[string]any) {
	if meta == nil {
		meta = map[string]any{}
	}
	meta["account"] = a.Name
	_ = s.Audit.Write(ctx, audit.Entry{Action: action, TargetType: "site", TargetID: site.String(), Result: audit.Success, Metadata: meta})
}

func (s *Server) registerWordPress() {
	tags := []string{"wordpress"}
	accepted := func(id, path, summary string) huma.Operation {
		o := op(id, http.MethodPost, path, summary, tags, false)
		o.DefaultStatus = http.StatusAccepted
		return o
	}
	type siteIn struct {
		ID uuid.UUID `path:"id"`
	}

	// loadWp loads a site for a WordPress change, rate-limited.
	loadWp := func(ctx context.Context, id uuid.UUID) (sqlc.Site, sqlc.HostingAccount, sqlc.WordpressInstall, uuid.UUID, error) {
		var inst sqlc.WordpressInstall
		p, err := s.active(ctx)
		if err != nil {
			return sqlc.Site{}, sqlc.HostingAccount{}, inst, uuid.Nil, err
		}
		site, a, err := s.loadSiteFor(ctx, id, authz.WpWrite)
		if err != nil {
			return site, a, inst, uuid.Nil, err
		}
		if err := s.limit(ctx, ratelimit.WordPressPerUser, p.UserID.String()); err != nil {
			return site, a, inst, uuid.Nil, err
		}
		// A running apply (provisioning) is fine: WP-CLI only needs the
		// container, and the agent refuses if it is not running.
		if a.Status == jobs.AccountDeleting || a.DesiredStatus == jobs.DesireDeleted {
			return site, a, inst, uuid.Nil, apiErr(http.StatusConflict, "account_deleting")
		}
		if a.Status == jobs.AccountSuspended || a.DesiredStatus == jobs.DesireSuspended {
			return site, a, inst, uuid.Nil, apiErr(http.StatusConflict, "account_suspended")
		}
		if site.Status == "deleting" {
			return site, a, inst, uuid.Nil, apiErr(http.StatusConflict, "site_not_active")
		}
		inst, err = s.Q.GetWordpressInstallForSite(ctx, site.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return site, a, inst, p.UserID, nil
		} else if err != nil {
			return site, a, inst, uuid.Nil, errInternal()
		}
		return site, a, inst, p.UserID, nil
	}

	type getOut struct {
		Body struct {
			Install    *wpBody `json:"install,omitempty" doc:"Absent when WordPress was never installed on the site"`
			CanInstall bool    `json:"can_install"`
			Blocker    string  `json:"blocker,omitempty" doc:"Why it cannot be installed now (an error code)"`
		}
	}
	huma.Register(s.api, op("getWordPress", http.MethodGet, "/api/v1/sites/{id}/wordpress", "WordPress on a site: version, plugins, themes, cache (as last checked)", tags, false),
		func(ctx context.Context, in *siteIn) (*getOut, error) {
			site, a, err := s.loadSiteFor(ctx, in.ID, authz.WpRead)
			if err != nil {
				return nil, err
			}
			o := &getOut{}
			inst, err := s.Q.GetWordpressInstallForSite(ctx, site.ID)
			switch {
			case err == nil:
				o.Body.Install = toWpBody(inst)
			case !errors.Is(err, pgx.ErrNoRows):
				return nil, errInternal()
			}
			if o.Body.Install == nil || inst.Status == "failed" {
				o.Body.Blocker = s.wpBlocker(ctx, site, a)
				o.Body.CanInstall = o.Body.Blocker == ""
			}
			return o, nil
		})

	type installIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Title      string `json:"title" minLength:"1" maxLength:"200" example:"My blog"`
			AdminUser  string `json:"admin_user" minLength:"1" maxLength:"60" pattern:"^[A-Za-z0-9_.@-]+$" example:"editor" doc:"Not \"admin\": a guessable name invites attacks"`
			AdminEmail string `json:"admin_email" maxLength:"254" example:"me@example.com"`
			Locale     string `json:"locale,omitempty" enum:"en_US,hi_IN" doc:"Language WordPress is installed in; default en_US"`
		}
	}
	type installOut struct {
		Body struct {
			Job           jobBody `json:"job"`
			AdminUser     string  `json:"admin_user"`
			AdminPassword string  `json:"admin_password" doc:"Shown once; never stored"`
			Install       *wpBody `json:"install"`
		}
	}
	huma.Register(s.api, accepted("installWordPress", "/api/v1/sites/{id}/wordpress", "Install WordPress and LiteSpeed Cache on a site; the admin password is shown once"),
		func(ctx context.Context, in *installIn) (*installOut, error) {
			site, a, inst, owner, err := loadWp(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			title := in.Body.Title
			if !wpUserRe.MatchString(in.Body.AdminUser) || hasControl(title) || trimmedEmpty(title) || !validEmail(in.Body.AdminEmail) {
				return nil, apiErr(http.StatusUnprocessableEntity, "invalid_wp_request")
			}
			if in.Body.AdminUser == "admin" || in.Body.AdminUser == "administrator" {
				return nil, apiErr(http.StatusUnprocessableEntity, "wp_admin_user_guessable")
			}
			if inst.ID != uuid.Nil && inst.Status != "failed" {
				return nil, apiErr(http.StatusConflict, "wp_already_installed")
			}
			if b := s.wpBlocker(ctx, site, a); b != "" {
				return nil, apiErr(http.StatusConflict, b)
			}
			inst, err = s.Q.StartWordpressInstall(ctx, sqlc.StartWordpressInstallParams{
				SiteID: site.ID, Path: site.DocRoot, AdminUser: in.Body.AdminUser, AdminEmail: in.Body.AdminEmail,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, apiErr(http.StatusConflict, "wp_already_installed")
			} else if err != nil {
				return nil, errInternal()
			}
			pw := newAdminPassword()
			sealed, err := s.Keys.Seal([]byte(pw), jobs.WpSecretAAD(site.ID))
			if err != nil {
				return nil, s.failWpStart(ctx, inst)
			}
			job, err := s.Jobs.EnqueueWpInstall(ctx, owner, a.ID, site.ID, jobs.WpInstallJob{
				Title: title, Locale: in.Body.Locale, SealedPassword: sealed,
			})
			if err != nil {
				return nil, s.failWpStart(ctx, inst)
			}
			s.auditWp(ctx, a, "wp.install", site.ID, map[string]any{"admin_user": in.Body.AdminUser, "job_id": job.ID.String()})
			o := &installOut{}
			o.Body.Job, o.Body.AdminUser, o.Body.AdminPassword, o.Body.Install = toJobBody(job), in.Body.AdminUser, pw, toWpBody(inst)
			return o, nil
		})

	type jobOut struct {
		Body struct {
			Job jobBody `json:"job"`
		}
	}
	// activeWp is loadWp for the toolkit: WordPress must be installed.
	activeWp := func(ctx context.Context, id uuid.UUID) (sqlc.Site, sqlc.HostingAccount, uuid.UUID, error) {
		site, a, inst, owner, err := loadWp(ctx, id)
		if err != nil {
			return site, a, owner, err
		}
		if inst.ID == uuid.Nil || inst.Status != "active" {
			return site, a, owner, apiErr(http.StatusConflict, "wp_not_installed")
		}
		if site.PhpVersion == nil {
			return site, a, owner, apiErr(http.StatusConflict, "wp_needs_php")
		}
		return site, a, owner, nil
	}
	started := func(ctx context.Context, a sqlc.HostingAccount, site uuid.UUID, action string, job sqlc.Job, err error, meta map[string]any) (*jobOut, error) {
		if err != nil {
			return nil, errInternal()
		}
		if meta == nil {
			meta = map[string]any{}
		}
		meta["job_id"] = job.ID.String()
		s.auditWp(ctx, a, action, site, meta)
		o := &jobOut{}
		o.Body.Job = toJobBody(job)
		return o, nil
	}

	huma.Register(s.api, accepted("scanWordPress", "/api/v1/sites/{id}/wordpress/scan", "Read WordPress versions, plugins and themes again, and check for updates"),
		func(ctx context.Context, in *siteIn) (*jobOut, error) {
			site, a, owner, err := activeWp(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			job, err := s.Jobs.EnqueueWpScan(ctx, owner, a.ID, site.ID)
			return started(ctx, a, site.ID, "wp.scan", job, err, nil)
		})

	type updateIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Core    bool     `json:"core,omitempty" doc:"Update WordPress itself to the newest version"`
			Plugins []string `json:"plugins,omitempty" maxItems:"200" doc:"Plugin slugs to update"`
			Themes  []string `json:"themes,omitempty" maxItems:"200" doc:"Theme slugs to update"`
		}
	}
	huma.Register(s.api, accepted("updateWordPress", "/api/v1/sites/{id}/wordpress/update", "Update WordPress core, plugins and themes"),
		func(ctx context.Context, in *updateIn) (*jobOut, error) {
			site, a, owner, err := activeWp(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if !in.Body.Core && len(in.Body.Plugins) == 0 && len(in.Body.Themes) == 0 {
				return nil, apiErr(http.StatusUnprocessableEntity, "invalid_wp_request")
			}
			for _, v := range slices.Concat(in.Body.Plugins, in.Body.Themes) {
				if !wpSlugRe.MatchString(v) {
					return nil, apiErr(http.StatusUnprocessableEntity, "invalid_wp_request")
				}
			}
			job, err := s.Jobs.EnqueueWpUpdate(ctx, owner, a.ID, site.ID, in.Body.Core, in.Body.Plugins, in.Body.Themes)
			return started(ctx, a, site.ID, "wp.update", job, err, map[string]any{
				"core": in.Body.Core, "plugins": in.Body.Plugins, "themes": in.Body.Themes,
			})
		})

	type cacheIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Enabled bool `json:"enabled"`
		}
	}
	huma.Register(s.api, accepted("setWordPressLsCache", "/api/v1/sites/{id}/wordpress/lscache", "Turn LiteSpeed Cache on or off"),
		func(ctx context.Context, in *cacheIn) (*jobOut, error) {
			site, a, owner, err := activeWp(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			job, err := s.Jobs.EnqueueWpLsCache(ctx, owner, a.ID, site.ID, in.Body.Enabled)
			return started(ctx, a, site.ID, "wp.lscache", job, err, map[string]any{"enabled": in.Body.Enabled})
		})

	huma.Register(s.api, accepted("purgeWordPressCache", "/api/v1/sites/{id}/wordpress/purge", "Purge the site's page cache"),
		func(ctx context.Context, in *siteIn) (*jobOut, error) {
			site, a, owner, err := activeWp(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			job, err := s.Jobs.EnqueueWpPurge(ctx, owner, a.ID, site.ID)
			return started(ctx, a, site.ID, "wp.purge", job, err, nil)
		})
}

// failWpStart marks an install that could not be queued as failed.
func (s *Server) failWpStart(ctx context.Context, inst sqlc.WordpressInstall) error {
	msg := "could not start"
	_ = s.Q.FailWordpressInstall(context.WithoutCancel(ctx), sqlc.FailWordpressInstallParams{ID: inst.ID, LastError: &msg})
	return errInternal()
}

func hasControl(s string) bool {
	return strings.ContainsFunc(s, unicode.IsControl)
}

func trimmedEmpty(s string) bool { return strings.TrimSpace(s) == "" }

// validEmail accepts a bare address (no display name), as WordPress needs.
func validEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && a.Name == "" && !strings.HasPrefix(s, "-")
}
