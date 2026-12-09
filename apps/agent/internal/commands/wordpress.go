package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/mail"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// WordPress (PLAN P1-D8).
//
// WP-CLI runs inside the account's own container (docker exec), as the
// account's uid, with the container's limits, read-only root, no
// capabilities and no-new-privileges: it has exactly the rights the
// account's PHP already has. The agent builds every argument from typed,
// validated fields and runs the phar with the PHP binary directly, never
// through a shell. WP_CLI_STRICT_ARGS_MODE keeps values after the command
// from being read as global options. Passwords go in on stdin (--prompt),
// never as arguments. WP-CLI echoes a prompted command, password included,
// on stdout, so stdout of those steps is never logged or returned; error
// messages come from stderr only, with the secrets scrubbed regardless.
//
// The site's own code (wp-config.php, plugins, wp-cli.yml) runs during
// these calls. That is the account's code in the account's container, so
// it gains nothing; but everything read back from WP-CLI is treated as
// untrusted: parsed with size and count limits.

var (
	errWpRequest     = status.Error(codes.InvalidArgument, "invalid_wp_request")
	errWpBusy        = status.Error(codes.Aborted, "wp_busy")
	errWpNotRunning  = status.Error(codes.FailedPrecondition, "wp_runtime_not_running")
	errWpDocRoot     = status.Error(codes.FailedPrecondition, "wp_docroot_missing")
	errWpNotEmpty    = status.Error(codes.FailedPrecondition, "wp_docroot_not_empty")
	errWpNotInstalld = status.Error(codes.FailedPrecondition, "wp_not_installed")
	errWpOutput      = status.Error(codes.Internal, "wp_bad_output")
)

const (
	// wpPhar is where the site image keeps WP-CLI (deploy/images/ols).
	wpPhar = "/usr/local/lib/orbio/wp-cli.phar"
	// lscacheSlug is LiteSpeed Cache's wordpress.org slug.
	lscacheSlug = "litespeed-cache"
	// lscacheDir holds each site's LiteSpeed cache, per vhost, in the home:
	// it counts against the account's disk and the agent can purge it.
	lscacheDir = ".lscache"

	wpMaxStdout  = 4 << 20
	wpMaxStderr  = 64 << 10
	wpMaxItems   = 500
	wpMaxUpdates = 200
	wpErrMax     = 300
)

var (
	wpUserRe   = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,60}$`)
	wpPassRe   = regexp.MustCompile(`^[A-Za-z0-9]{20,64}$`)
	wpLocaleRe = regexp.MustCompile(`^[a-z]{2,3}(_[A-Z]{2})?(_[a-z0-9]{2,12})?$`)
	// wpSlugRe is a plugin or theme folder name. It never starts with "-",
	// so it cannot be read as an option.
	wpSlugRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
)

// wpBusy holds one lock per site (account and document root).
var wpBusy sync.Map

func lockWp(key string) (func(), error) {
	m, _ := wpBusy.LoadOrStore(key, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	if !mu.TryLock() {
		return nil, errWpBusy
	}
	return mu.Unlock, nil
}

// wpTarget is a checked WordPress site.
type wpTarget struct {
	ref      *agentv1.AccountRef
	name     string
	uid, gid uint32
	docRoot  string
	php      string // "84"
	vhost    string
}

func (t wpTarget) dir() string { return ctrHome + "/" + t.docRoot }

// wpTarget checks the request's account and site, and that the account's
// container is running.
func (s *Service) wpTarget(ctx context.Context, ref *agentv1.AccountRef, site *agentv1.WpSite) (wpTarget, func(), error) {
	name, uid, err := s.checkRef(ref)
	if err != nil {
		return wpTarget{}, nil, err
	}
	if site == nil || !ValidDocRoot(site.GetDocRoot()) || !uuidRe.MatchString(site.GetSiteId()) ||
		!slices.Contains(s.Runtime.PHPVersions, site.GetPhpVersion()) {
		return wpTarget{}, nil, errWpRequest
	}
	if s.docker == nil || s.Runtime.Image == "" {
		return wpTarget{}, nil, errRuntimeUnavailable
	}
	if !s.host.isRoot() {
		return wpTarget{}, nil, errNotRoot
	}
	idx, err := s.passwd()
	if err != nil {
		return wpTarget{}, nil, err
	}
	e, ok := idx.byName[LinuxUserPrefix+name]
	if !ok {
		return wpTarget{}, nil, errMissing
	}
	if e.UID != uid {
		return wpTarget{}, nil, errConflict
	}
	st, err := s.docker.inspect(ctx, containerName(name))
	if err != nil {
		return wpTarget{}, nil, dockerFailure(err, "inspect")
	}
	if !st.Exists || st.State != "running" {
		return wpTarget{}, nil, errWpNotRunning
	}
	unlock, err := lockWp(name + "\x00" + site.GetDocRoot())
	if err != nil {
		return wpTarget{}, nil, err
	}
	return wpTarget{
		ref: ref, name: name, uid: uid, gid: e.GID, docRoot: site.GetDocRoot(),
		php: phpTag(site.GetPhpVersion()), vhost: vhostName(site.GetSiteId()),
	}, unlock, nil
}

// wpFailure is WP-CLI exiting non-zero: a result for the caller, not an
// RPC failure.
type wpFailure struct{ step, msg string }

func (f *wpFailure) Error() string { return f.step + ": " + f.msg }

// wpNetErrRe matches WP-CLI reporting a network failure (cURL errors such
// as 6, could not resolve host; 7, could not connect; 28, timeout; 35, TLS).
var wpNetErrRe = regexp.MustCompile(`cURL error (6|7|28|35|52|56):`)

// wpRetries is how often a step that talks to wordpress.org is tried.
var wpRetries, wpRetryWait = 3, 5 * time.Second

// wpNet runs a WP-CLI command that talks to wordpress.org, retrying a
// network failure a couple of times: these are usually brief.
func (s *Service) wpNet(ctx context.Context, t wpTarget, step string, timeout time.Duration, stdin []byte, secrets []string, args ...string) ([]byte, error) {
	for try := 1; ; try++ {
		out, err := s.wp(ctx, t, step, timeout, stdin, secrets, args...)
		var f *wpFailure
		if err == nil || !errors.As(err, &f) || !wpNetErrRe.MatchString(f.msg) || try >= wpRetries {
			return out, err
		}
		slog.Warn("wp.retry", "account", t.name, "step", step, "try", try, "err", f.msg)
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(wpRetryWait):
		}
	}
}

// wp runs one WP-CLI command. secrets are scrubbed from any message.
func (s *Service) wp(ctx context.Context, t wpTarget, step string, timeout time.Duration, stdin []byte, secrets []string, args ...string) ([]byte, error) {
	cmd := []string{
		// timeout(1) bounds the process even if the agent goes away.
		"timeout", "-k", "10", strconv.Itoa(int(timeout / time.Second)),
		"/usr/local/lsws/lsphp" + t.php + "/bin/php", "-d", "memory_limit=256M", "-d", "max_execution_time=0",
		wpPhar, "--path=" + t.dir(), "--no-color",
	}
	cmd = append(cmd, args...)
	ctx, cancel := context.WithTimeout(ctx, timeout+30*time.Second)
	defer cancel()
	res, err := s.docker.exec(ctx, containerName(t.name), execSpec{
		User: strconv.FormatUint(uint64(t.uid), 10) + ":" + strconv.FormatUint(uint64(t.gid), 10),
		Cmd:  cmd,
		Env: []string{
			"HOME=/tmp", "WP_CLI_CACHE_DIR=/tmp/wp-cli-cache", "WP_CLI_PACKAGES_DIR=/tmp/wp-cli-packages",
			"WP_CLI_DISABLE_AUTO_CHECK_UPDATE=1", "WP_CLI_STRICT_ARGS_MODE=1", "PAGER=cat",
		},
		WorkDir:   t.dir(),
		Stdin:     stdin,
		MaxStdout: wpMaxStdout,
		MaxStderr: wpMaxStderr,
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, &wpFailure{step, "timed out"}
		}
		return nil, dockerFailure(err, "exec")
	}
	if res.ExitCode != 0 {
		msg := wpErrorLine(string(res.Stderr))
		if res.ExitCode == 124 || res.ExitCode == 137 {
			msg = "timed out"
		}
		for _, sec := range secrets {
			if sec != "" {
				msg = strings.ReplaceAll(msg, sec, "********")
			}
		}
		return nil, &wpFailure{step, truncUTF8(msg, wpErrMax)}
	}
	return res.Stdout, nil
}

// wpErrorLine picks WP-CLI's last "Error:" message (with up to three
// detail lines after one ending in ":"), or else the last line.
func wpErrorLine(stderr string) string {
	var lines []string
	for line := range strings.SplitSeq(stderr, "\n") {
		line = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, line))
		if line != "" {
			lines = append(lines, line)
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if msg, ok := strings.CutPrefix(lines[i], "Error:"); ok {
			msg = strings.TrimSpace(msg)
			if strings.HasSuffix(msg, ":") {
				msg = strings.Join(append([]string{msg}, lines[i+1:min(i+4, len(lines))]...), " ")
			}
			return msg
		}
	}
	if len(lines) > 0 {
		return lines[len(lines)-1]
	}
	return "WP-CLI failed"
}

// checkInstall validates a WpInstallRequest's own fields.
func (s *Service) checkInstall(name string, req *agentv1.WpInstallRequest) error {
	u, err := url.Parse(req.GetUrl())
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Port() != "" ||
		!ValidHostname(u.Hostname()) || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return errWpRequest
	}
	title := req.GetTitle()
	if title == "" || len([]rune(title)) > 200 || strings.ContainsFunc(title, unicode.IsControl) || strings.TrimSpace(title) == "" {
		return errWpRequest
	}
	if !wpUserRe.MatchString(req.GetAdminUser()) || !wpPassRe.MatchString(req.GetAdminPassword()) {
		return errWpRequest
	}
	email := req.GetAdminEmail()
	if a, err := mail.ParseAddress(email); err != nil || a.Address != email || a.Name != "" || len(email) > 254 || strings.HasPrefix(email, "-") {
		return errWpRequest
	}
	if loc := req.GetLocale(); loc != "" && !wpLocaleRe.MatchString(loc) {
		return errWpRequest
	}
	prefix := name + "_"
	if !fullNameRe.MatchString(req.GetDbName()) || !strings.HasPrefix(req.GetDbName(), prefix) ||
		!fullNameRe.MatchString(req.GetDbUser()) || !strings.HasPrefix(req.GetDbUser(), prefix) ||
		!passwordRe.MatchString(req.GetDbPassword()) {
		return errWpRequest
	}
	if s.Databases.Socket == "" {
		return errDatabasesOff
	}
	return nil
}

// WpInstall installs WordPress and LiteSpeed Cache into an empty document root.
func (s *Service) WpInstall(ctx context.Context, req *agentv1.WpInstallRequest) (*agentv1.WpInstallResponse, error) {
	t, unlock, err := s.wpTarget(ctx, req.GetAccount(), req.GetSite())
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := s.checkInstall(t.name, req); err != nil {
		return nil, err
	}

	var hadStarter bool
	if err := s.inHome(ctx, t.ref, func(r *os.Root) error {
		var err error
		hadStarter, err = prepareWpRoot(r, t.docRoot)
		return err
	}); err != nil {
		return nil, err
	}

	secrets := []string{req.GetAdminPassword(), req.GetDbPassword()}
	locale := req.GetLocale()
	if locale == "" {
		locale = "en_US"
	}
	steps := []struct {
		name    string
		timeout time.Duration
		stdin   []byte
		args    []string
	}{
		{"download", 10 * time.Minute, nil, []string{"core", "download", "--locale=" + locale, "--force"}},
		{"verify_checksums", 2 * time.Minute, nil, []string{"core", "verify-checksums"}},
		{"config", 2 * time.Minute, []byte(req.GetDbPassword() + "\n"), []string{
			// --prompt is a global option: before the command in strict mode.
			"--prompt=dbpass", "config", "create", "--dbname=" + req.GetDbName(), "--dbuser=" + req.GetDbUser(),
			"--dbhost=localhost:/run/mysqld/" + path.Base(s.Databases.Socket),
			"--dbcharset=utf8mb4", "--locale=" + locale,
		}},
		{"install", 5 * time.Minute, []byte(req.GetAdminPassword() + "\n"), []string{
			"--prompt=admin_password", "core", "install", "--url=" + strings.TrimSuffix(req.GetUrl(), "/"), "--title=" + req.GetTitle(),
			"--admin_user=" + req.GetAdminUser(), "--admin_email=" + req.GetAdminEmail(),
			"--skip-email",
		}},
		{"lscache_install", 5 * time.Minute, nil, []string{"plugin", "install", lscacheSlug, "--activate"}},
		{"lscache_enable", 2 * time.Minute, nil, []string{"litespeed-option", "set", "cache", "true"}},
	}
	for _, st := range steps {
		run := s.wp
		if st.name == "download" || st.name == "verify_checksums" || st.name == "lscache_install" {
			run = s.wpNet
		}
		if _, err := run(ctx, t, st.name, st.timeout, st.stdin, secrets, st.args...); err != nil {
			// Put the document root back the way it was: empty, or with the
			// starter page. It held nothing else when the install began.
			cerr := s.inHome(context.WithoutCancel(ctx), t.ref, func(r *os.Root) error {
				return clearWpRoot(r, t.docRoot, hadStarter)
			})
			if cerr != nil {
				slog.Warn("wp.install.cleanup", "account", t.name, "err", cerr)
			}
			var f *wpFailure
			if errors.As(err, &f) {
				return &agentv1.WpInstallResponse{FailedStep: f.step, Error: f.msg}, nil
			}
			return nil, err
		}
	}
	state, err := s.wpState(ctx, t)
	if err != nil {
		var f *wpFailure
		if errors.As(err, &f) {
			return &agentv1.WpInstallResponse{FailedStep: f.step, Error: f.msg}, nil
		}
		return nil, err
	}
	return &agentv1.WpInstallResponse{Ok: true, State: state}, nil
}

// prepareWpRoot checks that the document root is empty or holds only the
// agent's starter page, and removes that page.
func prepareWpRoot(r *os.Root, docRoot string) (hadStarter bool, err error) {
	f, err := r.Open(docRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return false, errWpDocRoot
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.IsDir() {
		return false, errWpDocRoot
	}
	ents, err := f.ReadDir(3)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	for _, e := range ents {
		if e.Name() != "index.html" || !e.Type().IsRegular() {
			return false, errWpNotEmpty
		}
		b, err := r.ReadFile(docRoot + "/index.html")
		if err != nil || !bytes.Equal(b, starterIndex) {
			return false, errWpNotEmpty
		}
		hadStarter = true
	}
	if hadStarter {
		if err := r.Remove(docRoot + "/index.html"); err != nil {
			return false, err
		}
	}
	return hadStarter, nil
}

// clearWpRoot empties the document root and optionally restores the
// starter page.
func clearWpRoot(r *os.Root, docRoot string, starter bool) error {
	f, err := r.Open(docRoot)
	if err != nil {
		return err
	}
	ents, _ := f.ReadDir(-1)
	_ = f.Close()
	var first error
	for _, e := range ents {
		if err := r.RemoveAll(docRoot + "/" + e.Name()); err != nil && first == nil {
			first = err
		}
	}
	if starter && first == nil {
		first = r.WriteFile(docRoot+"/index.html", starterIndex, 0o644)
	}
	return first
}

// wpItem is one row of `plugin list` / `theme list`.
type wpItem struct {
	Name          string `json:"name"`
	Title         string `json:"title"`
	Status        string `json:"status"`
	Version       string `json:"version"`
	UpdateVersion string `json:"update_version"`
}

func clip(s string) string { return truncUTF8(strings.TrimSpace(s), 200) }

func parseItems(b []byte) ([]*agentv1.WpComponent, error) {
	var items []wpItem
	if err := json.Unmarshal(bytes.TrimSpace(b), &items); err != nil {
		return nil, errWpOutput
	}
	if len(items) > wpMaxItems {
		items = items[:wpMaxItems]
	}
	out := make([]*agentv1.WpComponent, 0, len(items))
	for _, it := range items {
		out = append(out, &agentv1.WpComponent{
			Name: clip(it.Name), Title: clip(it.Title), Status: clip(it.Status),
			Version: clip(it.Version), UpdateVersion: clip(it.UpdateVersion),
		})
	}
	return out, nil
}

// wpState reads what is installed. The caller holds the site's lock.
func (s *Service) wpState(ctx context.Context, t wpTarget) (*agentv1.WpState, error) {
	if _, err := s.wp(ctx, t, "is_installed", time.Minute, nil, nil, "core", "is-installed"); err != nil {
		var f *wpFailure
		if errors.As(err, &f) {
			return nil, errWpNotInstalld
		}
		return nil, err
	}
	st := &agentv1.WpState{}
	b, err := s.wp(ctx, t, "version", time.Minute, nil, nil, "core", "version")
	if err != nil {
		return nil, err
	}
	st.Version = clip(string(b))
	// check-update asks api.wordpress.org; without an answer the rest is
	// still worth showing.
	if b, err := s.wp(ctx, t, "check_update", 2*time.Minute, nil, nil, "core", "check-update", "--format=json"); err == nil {
		var ups []struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(bytes.TrimSpace(b), &ups) == nil && len(ups) > 0 {
			st.UpdateVersion = clip(ups[0].Version)
		}
	}
	fields := "--fields=name,title,status,version,update_version"
	if b, err = s.wp(ctx, t, "plugins", 2*time.Minute, nil, nil, "plugin", "list", "--format=json", fields); err != nil {
		return nil, err
	}
	if st.Plugins, err = parseItems(b); err != nil {
		return nil, err
	}
	if b, err = s.wp(ctx, t, "themes", 2*time.Minute, nil, nil, "theme", "list", "--format=json", fields); err != nil {
		return nil, err
	}
	if st.Themes, err = parseItems(b); err != nil {
		return nil, err
	}
	for _, p := range st.Plugins {
		if p.Name == lscacheSlug && (p.Status == "active" || p.Status == "active-network") {
			st.LscacheActive = true
		}
	}
	if st.LscacheActive {
		b, err := s.wp(ctx, t, "lscache_status", time.Minute, nil, nil, "litespeed-option", "get", "cache")
		if err != nil {
			return nil, err
		}
		v := strings.ToLower(strings.TrimSpace(string(b)))
		st.LscacheEnabled = v == "1" || v == "true"
	}
	return st, nil
}

// WpList reads a site's WordPress state.
func (s *Service) WpList(ctx context.Context, req *agentv1.WpListRequest) (*agentv1.WpListResponse, error) {
	t, unlock, err := s.wpTarget(ctx, req.GetAccount(), req.GetSite())
	if err != nil {
		return nil, err
	}
	defer unlock()
	st, err := s.wpState(ctx, t)
	if err != nil {
		var f *wpFailure
		if errors.As(err, &f) {
			return &agentv1.WpListResponse{Error: f.Error()}, nil
		}
		return nil, err
	}
	return &agentv1.WpListResponse{Ok: true, State: st}, nil
}

func checkSlugs(in []string) ([]string, error) {
	if len(in) > wpMaxUpdates {
		return nil, errWpRequest
	}
	out := make([]string, 0, len(in))
	for _, v := range in {
		if !wpSlugRe.MatchString(v) {
			return nil, errWpRequest
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

// WpUpdate updates core, plugins and themes, then verifies core.
func (s *Service) WpUpdate(ctx context.Context, req *agentv1.WpUpdateRequest) (*agentv1.WpUpdateResponse, error) {
	plugins, err := checkSlugs(req.GetPlugins())
	if err != nil {
		return nil, err
	}
	themes, err := checkSlugs(req.GetThemes())
	if err != nil {
		return nil, err
	}
	if !req.GetCore() && len(plugins) == 0 && len(themes) == 0 {
		return nil, errWpRequest
	}
	t, unlock, err := s.wpTarget(ctx, req.GetAccount(), req.GetSite())
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := s.wp(ctx, t, "is_installed", time.Minute, nil, nil, "core", "is-installed"); err != nil {
		var f *wpFailure
		if errors.As(err, &f) {
			return nil, errWpNotInstalld
		}
		return nil, err
	}

	type step struct {
		name    string
		timeout time.Duration
		args    []string
	}
	var steps []step
	if req.GetCore() {
		steps = append(steps,
			step{"core_update", 15 * time.Minute, []string{"core", "update"}},
			step{"core_update_db", 10 * time.Minute, []string{"core", "update-db"}})
	}
	if len(plugins) > 0 {
		steps = append(steps, step{"plugin_update", 15 * time.Minute, append([]string{"plugin", "update"}, plugins...)})
	}
	if len(themes) > 0 {
		steps = append(steps, step{"theme_update", 15 * time.Minute, append([]string{"theme", "update"}, themes...)})
	}
	steps = append(steps, step{"verify_checksums", 2 * time.Minute, []string{"core", "verify-checksums"}})

	resp := &agentv1.WpUpdateResponse{Ok: true}
	for _, st := range steps {
		if _, err := s.wpNet(ctx, t, st.name, st.timeout, nil, nil, st.args...); err != nil {
			var f *wpFailure
			if !errors.As(err, &f) {
				return nil, err
			}
			resp = &agentv1.WpUpdateResponse{FailedStep: f.step, Error: f.msg}
			break
		}
	}
	if st, err := s.wpState(ctx, t); err == nil {
		resp.State = st
	} else if resp.GetOk() {
		var f *wpFailure
		if !errors.As(err, &f) {
			return nil, err
		}
		resp = &agentv1.WpUpdateResponse{FailedStep: f.step, Error: f.msg}
	}
	return resp, nil
}

// WpLsCache turns LiteSpeed Cache on or off, or purges the site's cache.
func (s *Service) WpLsCache(ctx context.Context, req *agentv1.WpLsCacheRequest) (*agentv1.WpLsCacheResponse, error) {
	action := req.GetAction()
	switch action {
	case agentv1.WpCacheAction_WP_CACHE_ACTION_ENABLE, agentv1.WpCacheAction_WP_CACHE_ACTION_DISABLE,
		agentv1.WpCacheAction_WP_CACHE_ACTION_PURGE:
	default:
		return nil, errWpRequest
	}
	t, unlock, err := s.wpTarget(ctx, req.GetAccount(), req.GetSite())
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := s.wp(ctx, t, "is_installed", time.Minute, nil, nil, "core", "is-installed"); err != nil {
		var f *wpFailure
		if errors.As(err, &f) {
			return nil, errWpNotInstalld
		}
		return nil, err
	}
	fail := func(err error) (*agentv1.WpLsCacheResponse, error) {
		var f *wpFailure
		if errors.As(err, &f) {
			return &agentv1.WpLsCacheResponse{Error: f.Error()}, nil
		}
		return nil, err
	}
	active := func() (bool, error) {
		_, err := s.wp(ctx, t, "lscache_active", time.Minute, nil, nil, "plugin", "is-active", lscacheSlug)
		var f *wpFailure
		if errors.As(err, &f) {
			return false, nil
		}
		return err == nil, err
	}

	switch action {
	case agentv1.WpCacheAction_WP_CACHE_ACTION_ENABLE:
		on, err := active()
		if err != nil {
			return fail(err)
		}
		if !on {
			// Installs it from wordpress.org if it is missing; activates it.
			if _, err := s.wpNet(ctx, t, "lscache_install", 5*time.Minute, nil, nil, "plugin", "install", lscacheSlug, "--activate"); err != nil {
				return fail(err)
			}
		}
		if _, err := s.wp(ctx, t, "lscache_enable", time.Minute, nil, nil, "litespeed-option", "set", "cache", "true"); err != nil {
			return fail(err)
		}
		return &agentv1.WpLsCacheResponse{Ok: true, LscacheEnabled: true}, nil

	case agentv1.WpCacheAction_WP_CACHE_ACTION_DISABLE:
		on, err := active()
		if err != nil {
			return fail(err)
		}
		if on {
			if _, err := s.wp(ctx, t, "lscache_disable", time.Minute, nil, nil, "litespeed-option", "set", "cache", "false"); err != nil {
				return fail(err)
			}
		}
		if err := s.purgeCacheDir(ctx, t); err != nil {
			return nil, err
		}
		return &agentv1.WpLsCacheResponse{Ok: true}, nil

	default: // purge
		on, err := active()
		if err != nil {
			return fail(err)
		}
		if on {
			// The plugin's own purge also clears what it tracks (CSS/JS
			// optimisation files). From the CLI it cannot always reach the
			// web server; removing the cache directory below covers that.
			if _, err := s.wp(ctx, t, "lscache_purge", 2*time.Minute, nil, nil, "litespeed-purge", "all"); err != nil {
				var f *wpFailure
				if !errors.As(err, &f) {
					return nil, err
				}
			}
		}
		if err := s.purgeCacheDir(ctx, t); err != nil {
			return nil, err
		}
		enabled := false
		if on {
			b, err := s.wp(ctx, t, "lscache_status", time.Minute, nil, nil, "litespeed-option", "get", "cache")
			if err != nil {
				return fail(err)
			}
			v := strings.ToLower(strings.TrimSpace(string(b)))
			enabled = v == "1" || v == "true"
		}
		return &agentv1.WpLsCacheResponse{Ok: true, LscacheEnabled: enabled}, nil
	}
}

// purgeCacheDir removes the site's page cache from the home, as the
// account's user. The web server starts a new one on the next request.
func (s *Service) purgeCacheDir(ctx context.Context, t wpTarget) error {
	return s.inHome(ctx, t.ref, func(r *os.Root) error {
		err := r.RemoveAll(lscacheDir + "/" + t.vhost)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
}
