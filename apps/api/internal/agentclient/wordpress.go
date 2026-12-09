package agentclient

import (
	"context"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// WordPress calls run WP-CLI in the account's container. Install and
// update download from wordpress.org; the agent bounds each WP-CLI step.
const (
	wpLongTimeout  = 45 * time.Minute
	wpShortTimeout = 10 * time.Minute
)

// WpSite says where a WordPress site is.
type WpSite struct {
	SiteID, DocRoot, PHPVersion string
}

func (w WpSite) pb() *agentv1.WpSite {
	return &agentv1.WpSite{SiteId: w.SiteID, DocRoot: w.DocRoot, PhpVersion: w.PHPVersion}
}

// WpInstallParams are the typed inputs of an install.
type WpInstallParams struct {
	URL, Title, AdminUser, AdminEmail, AdminPassword, Locale string
	// Full database and user names, and the user's password.
	DbName, DbUser, DbPassword string
}

// WpInstall installs WordPress and LiteSpeed Cache.
func (c *Client) WpInstall(ctx context.Context, a Account, site WpSite, p WpInstallParams) (*agentv1.WpInstallResponse, error) {
	ctx, cancel := c.call(ctx, wpLongTimeout)
	defer cancel()
	return c.api.WpInstall(ctx, &agentv1.WpInstallRequest{
		Meta: Meta(ctx), Account: a.ref(), Site: site.pb(), Url: p.URL, Title: p.Title,
		AdminUser: p.AdminUser, AdminEmail: p.AdminEmail, AdminPassword: p.AdminPassword, Locale: p.Locale,
		DbName: p.DbName, DbUser: p.DbUser, DbPassword: p.DbPassword,
	})
}

// WpList reads a site's WordPress state.
func (c *Client) WpList(ctx context.Context, a Account, site WpSite) (*agentv1.WpListResponse, error) {
	ctx, cancel := c.call(ctx, wpShortTimeout)
	defer cancel()
	return c.api.WpList(ctx, &agentv1.WpListRequest{Meta: Meta(ctx), Account: a.ref(), Site: site.pb()})
}

// WpUpdate updates core and the named plugins and themes.
func (c *Client) WpUpdate(ctx context.Context, a Account, site WpSite, core bool, plugins, themes []string) (*agentv1.WpUpdateResponse, error) {
	ctx, cancel := c.call(ctx, wpLongTimeout)
	defer cancel()
	return c.api.WpUpdate(ctx, &agentv1.WpUpdateRequest{
		Meta: Meta(ctx), Account: a.ref(), Site: site.pb(), Core: core, Plugins: plugins, Themes: themes,
	})
}

// WpCacheAction is what WpLsCache does.
type WpCacheAction = agentv1.WpCacheAction

// Cache actions.
const (
	WpCacheEnable  = agentv1.WpCacheAction_WP_CACHE_ACTION_ENABLE
	WpCacheDisable = agentv1.WpCacheAction_WP_CACHE_ACTION_DISABLE
	WpCachePurge   = agentv1.WpCacheAction_WP_CACHE_ACTION_PURGE
)

// WpLsCache turns LiteSpeed Cache on or off, or purges it.
func (c *Client) WpLsCache(ctx context.Context, a Account, site WpSite, action WpCacheAction) (*agentv1.WpLsCacheResponse, error) {
	ctx, cancel := c.call(ctx, wpShortTimeout)
	defer cancel()
	return c.api.WpLsCache(ctx, &agentv1.WpLsCacheRequest{Meta: Meta(ctx), Account: a.ref(), Site: site.pb(), Action: action})
}
