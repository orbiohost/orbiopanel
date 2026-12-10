package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Apps (PLAN §15, Phase 2a). An app is built from Git in a short-lived
// build container and runs in its own container, both from the app image,
// as the account's uid, with the same hardening as the site container.
// Every file operation on the release folders happens inside those
// containers, where the home is mounted the same way it is in the site
// container: a symlink the customer plants resolves inside the container,
// never on the host.

// Labels on app and build containers (besides labelAccount).
const (
	labelApp     = "org.orbiopanel.app"
	labelRelease = "org.orbiopanel.release"
	labelKind    = "org.orbiopanel.kind" // "app" or "build"
	labelPort    = "org.orbiopanel.port"
)

// Build limits (P2-D11).
const (
	buildMemoryBytes = 2 << 30
	buildNanoCPUs    = 2_000_000_000
	buildPids        = 2048
	buildTimeout     = 15 * time.Minute
	maxBuildLines    = 10000
	maxBuildLine     = 4096
	maxAppCommand    = 4096
	healthTimeout    = 60 * time.Second
	logTailLines     = 100
	maxEnvVars       = 100
	maxEnvValue      = 8 << 10
)

// appEntry is the image's fixed entry point: it puts the chosen Node.js
// version on PATH and runs $ORBIO_CMD with bash.
const appEntry = "/usr/local/lib/orbio/orbio-app"

var (
	errAppsUnavailable = status.Error(codes.FailedPrecondition, "apps_unavailable")
	errInvalidApp      = status.Error(codes.InvalidArgument, "invalid_app_request")
	errBuildBusy       = status.Error(codes.FailedPrecondition, "build_busy")
	errCloneFailed     = status.Error(codes.Aborted, "clone_failed")
	errBuildFailed     = status.Error(codes.Aborted, "build_failed")
	errReleaseFailed   = status.Error(codes.Aborted, "release_command_failed")
	errBuildTimeout    = status.Error(codes.DeadlineExceeded, "build_timeout")
	errReleaseMissing  = status.Error(codes.FailedPrecondition, "release_missing")
)

var (
	appNameRe   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}[a-z0-9]$`)
	commitRe    = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	branchRe    = regexp.MustCompile(`^[A-Za-z0-9._/+-]{1,100}$`)
	gitPathRe   = regexp.MustCompile(`^(/[A-Za-z0-9._~+-]+){1,10}/?$`)
	healthRe    = regexp.MustCompile(`^/[!-~]{0,199}$`)
	envNameRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	gitURLBlock = "#?@\\'\"`<>{}|^"
	// scp-style SSH URLs: user@host:path (the path relative to the user's
	// home on the server, as GitHub and GitLab use).
	gitSCPRe     = regexp.MustCompile(`^([a-z][a-z0-9_-]{0,31})@([A-Za-z0-9.-]{1,253}):([A-Za-z0-9._~+-]+(/[A-Za-z0-9._~+-]+){0,9}/?)$`)
	gitUserRe    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	hostKeyRe    = regexp.MustCompile(`^(ssh-ed25519|ecdsa-sha2-nistp(256|384|521)|ssh-rsa) [A-Za-z0-9+/]{16,}={0,2}$`)
	deployKeyPEM = "-----BEGIN OPENSSH PRIVATE KEY-----\n"
)

// validAppRef checks an AppRef and returns the account name, uid, app id
// and app name.
func (s *Service) validAppRef(ref *agentv1.AppRef) (acct string, uid uint32, id, name string, err error) {
	acct, uid, err = s.checkRef(ref.GetAccount())
	if err != nil {
		return "", 0, "", "", err
	}
	id, name = ref.GetId(), ref.GetName()
	if !uuidRe.MatchString(id) || !appNameRe.MatchString(name) {
		return "", 0, "", "", errInvalidApp
	}
	return acct, uid, id, name, nil
}

// ValidGitURL repeats the API's rules (P2-C4): https only, a DNS name or a
// public IP, no credentials, query or fragment, a plain path.
func ValidGitURL(raw string) bool {
	_, _, ok := sshGitTarget(raw)
	return ok || validHTTPSGitURL(raw)
}

// publicGitHost reports whether h is a DNS name or a public IP address.
func publicGitHost(h string) bool {
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback()
	}
	return ValidHostname(strings.ToLower(h))
}

// sshGitTarget checks an SSH Git URL (ssh://user@host[:port]/path or
// user@host:path) and returns its host and port. A user is required (Git
// servers take keys for one, usually "git"); no password, query, fragment,
// IPv6 literal or path Git could read another way.
func sshGitTarget(raw string) (host string, port int, ok bool) {
	if len(raw) > 512 {
		return "", 0, false
	}
	for _, c := range raw {
		if c <= ' ' || c >= 0x7f || (c != '@' && strings.ContainsRune(gitURLBlock, c)) {
			return "", 0, false
		}
	}
	if strings.Count(raw, "@") != 1 {
		return "", 0, false
	}
	pathOK := func(p string) bool {
		return !strings.Contains(p, "/../") && !strings.HasSuffix(p, "/..") && !strings.HasPrefix(p, "../") && p != ".." &&
			!strings.Contains(p, "/./") && !strings.HasPrefix(p, "-")
	}
	if strings.HasPrefix(raw, "ssh://") {
		u, err := url.Parse(raw)
		if err != nil || u.User == nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
			return "", 0, false
		}
		if _, hasPw := u.User.Password(); hasPw || !gitUserRe.MatchString(u.User.Username()) {
			return "", 0, false
		}
		host, port = u.Hostname(), 22
		if p := u.Port(); p != "" {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 || p[0] == '0' {
				return "", 0, false
			}
			port = n
		}
		if strings.Contains(host, ":") || !publicGitHost(host) || !gitPathRe.MatchString(u.Path) || !pathOK(u.Path) {
			return "", 0, false
		}
		return host, port, true
	}
	m := gitSCPRe.FindStringSubmatch(raw)
	if m == nil || !publicGitHost(m[2]) || !pathOK(m[3]) {
		return "", 0, false
	}
	return m[2], 22, true
}

func validHTTPSGitURL(raw string) bool {
	if len(raw) > 512 || !strings.HasPrefix(raw, "https://") {
		return false
	}
	for _, c := range raw {
		if c <= ' ' || c >= 0x7f || strings.ContainsRune(gitURLBlock, c) {
			return false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() {
			return false
		}
	} else if !ValidHostname(strings.ToLower(host)) {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 || p[0] == '0' {
			return false
		}
	}
	return gitPathRe.MatchString(u.Path) && !strings.Contains(u.Path, "/../") && !strings.HasSuffix(u.Path, "/..")
}

// ValidGitBranch is a subset of git check-ref-format that cannot be read
// as an option.
func ValidGitBranch(b string) bool {
	if !branchRe.MatchString(b) || strings.HasPrefix(b, "-") || strings.HasPrefix(b, "/") || strings.HasSuffix(b, "/") ||
		strings.HasSuffix(b, ".") || strings.HasSuffix(b, ".lock") || strings.Contains(b, "..") || strings.Contains(b, "//") ||
		strings.Contains(b, "/.") || strings.HasPrefix(b, ".") {
		return false
	}
	return true
}

// ValidAppCommand checks a customer command's shape (P1-C56): one line,
// at most 4096 bytes, valid UTF-8, no control characters but tab. Its
// meaning is the customer's business; it runs only in their container.
func ValidAppCommand(c string, required bool) bool {
	if c == "" {
		return !required
	}
	if len(c) > maxAppCommand || !utf8.ValidString(c) || strings.TrimSpace(c) == "" {
		return false
	}
	for _, r := range c {
		if (r < 0x20 && r != '\t') || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == 0x2028 || r == 0x2029 {
			return false
		}
	}
	return true
}

// ValidEnvName reports whether an app may set this variable: the agent
// sets PORT, HOME, PATH and ORBIO_* itself.
func ValidEnvName(n string) bool {
	if !envNameRe.MatchString(n) {
		return false
	}
	u := strings.ToUpper(n)
	return u != "PORT" && u != "HOME" && u != "PATH" && !strings.HasPrefix(u, "ORBIO_")
}

// validEnv checks an app's variables and returns them as NAME=value.
func validEnv(vars []*agentv1.EnvVar) ([]string, error) {
	if len(vars) > maxEnvVars {
		return nil, errInvalidApp
	}
	out := make([]string, 0, len(vars))
	seen := make(map[string]bool, len(vars))
	for _, v := range vars {
		n, val := v.GetName(), v.GetValue()
		if !ValidEnvName(n) || seen[n] || len(val) > maxEnvValue || !utf8.ValidString(val) || strings.ContainsRune(val, 0) {
			return nil, errInvalidApp
		}
		seen[n] = true
		out = append(out, n+"="+val)
	}
	return out, nil
}

// mergeEnv joins defaults, the app's variables and the agent's fixed
// variables; a later list wins over an earlier one for the same name.
func mergeEnv(lists ...[]string) []string {
	idx := map[string]int{}
	var out []string
	for _, l := range lists {
		for _, kv := range l {
			n, _, _ := strings.Cut(kv, "=")
			if i, ok := idx[n]; ok {
				out[i] = kv
				continue
			}
			idx[n] = len(out)
			out = append(out, kv)
		}
	}
	return out
}

// checkRuntime returns the runtime's settings if it is configured and
// offers the version.
func (s *Service) checkRuntime(runtime, version string) (appRuntime, error) {
	rt, ok := s.Runtime.appRuntime(runtime)
	if !ok {
		if runtime == "node" || runtime == "python" || runtime == "ruby" {
			return appRuntime{}, errAppsUnavailable
		}
		return appRuntime{}, errInvalidApp
	}
	if !slices.Contains(rt.versions, version) {
		return appRuntime{}, errInvalidApp
	}
	return rt, nil
}

// appUser looks up the account's Linux user and checks its uid.
func (s *Service) appUser(acct string, uid uint32) (PasswdEntry, error) {
	idx, err := s.passwd()
	if err != nil {
		return PasswdEntry{}, err
	}
	e, ok := idx.byName[LinuxUserPrefix+acct]
	if !ok {
		return PasswdEntry{}, errMissing
	}
	if e.UID != uid {
		return PasswdEntry{}, errConflict
	}
	return e, nil
}

func (s *Service) appsReady() error {
	if s.docker == nil || !s.Runtime.appsConfigured() {
		return errAppsUnavailable
	}
	if !s.host.isRoot() {
		return errNotRoot
	}
	return nil
}

// Paths inside app and build containers.
func appDir(name string) string                { return ctrHome + "/apps/" + name }
func releaseDir(name, releaseID string) string { return appDir(name) + "/releases/" + releaseID }

func buildContainer(releaseID string) string { return "orbio-build-" + releaseID }
func appContainer(releaseID string, port uint32) string {
	return "orbio-app-" + releaseID + "-" + strconv.FormatUint(uint64(port), 10)
}

// appBinds are the mounts of app and build containers: the home, the
// account's passwd and group files and MariaDB's socket, as in the site
// container.
func (s *Service) appBinds(acct string) []bindMount {
	dir := path.Join(s.Runtime.Root, acct)
	return append([]bindMount{
		{Source: s.home(acct), Target: ctrHome},
		{Source: path.Join(dir, "passwd"), Target: "/etc/passwd", ReadOnly: true},
		{Source: path.Join(dir, "group"), Target: "/etc/group", ReadOnly: true},
	}, s.mariadbMount()...)
}

func userSpec(e PasswdEntry) string {
	return strconv.FormatUint(uint64(e.UID), 10) + ":" + strconv.FormatUint(uint64(e.GID), 10)
}

// buildLocks makes builds take turns per account (P2-D11).
var buildLocks sync.Map

// lineSink turns a byte stream into sanitised lines sent on the build
// stream, at most maxBuildLines in all.
type lineSink struct {
	send   func(*agentv1.BuildLine) error
	step   agentv1.BuildStep
	stderr bool
	buf    []byte
	count  *int
	err    error
}

func (l *lineSink) Write(p []byte) (int, error) {
	for _, c := range p {
		if c == '\n' || c == '\r' {
			l.flush()
			continue
		}
		l.buf = append(l.buf, c)
		if len(l.buf) >= maxBuildLine {
			l.flush()
		}
	}
	return len(p), nil
}

func (l *lineSink) flush() {
	if len(l.buf) == 0 {
		return
	}
	text := cleanLine(l.buf)
	l.buf = l.buf[:0]
	if text == "" || l.err != nil {
		return
	}
	*l.count++
	switch {
	case *l.count == maxBuildLines+1:
		text, l.stderr = "(more output was left out)", true
	case *l.count > maxBuildLines+1:
		return
	}
	l.err = l.send(&agentv1.BuildLine{Step: l.step, Stderr: l.stderr, Text: text})
}

// cleanLine makes valid UTF-8 without control characters (ANSI colour
// codes lose their ESC and become visible noise, so they are dropped).
func cleanLine(b []byte) string {
	b = ansiRe.ReplaceAll(b, nil)
	s := strings.ToValidUTF8(string(b), "?")
	var sb strings.Builder
	for _, r := range s {
		if r == '\t' || (r >= 0x20 && r != 0x7f && (r < 0x80 || r >= 0xa0)) {
			sb.WriteRune(r)
		}
	}
	return strings.TrimRight(sb.String(), " \t")
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// BuildRelease clones and builds one release in a build container.
func (s *Service) BuildRelease(req *agentv1.BuildReleaseRequest, stream grpc.ServerStreamingServer[agentv1.BuildReleaseResponse]) error {
	acct, uid, appID, name, err := s.validAppRef(req.GetApp())
	if err != nil {
		return err
	}
	if err := s.appsReady(); err != nil {
		return err
	}
	rid := req.GetReleaseId()
	commit := req.GetCommit()
	if !uuidRe.MatchString(rid) || !ValidGitURL(req.GetGitUrl()) || !ValidGitBranch(req.GetGitBranch()) ||
		(commit != "" && !commitRe.MatchString(commit)) ||
		!ValidAppCommand(req.GetBuildCmd(), false) || !ValidAppCommand(req.GetReleaseCmd(), false) {
		return errInvalidApp
	}
	rt, err := s.checkRuntime(req.GetRuntime(), req.GetRuntimeVersion())
	if err != nil {
		return err
	}
	appEnv, err := validEnv(req.GetEnv())
	if err != nil {
		return err
	}
	// SSH clones need the app's deploy key; HTTPS ones never get it.
	sshHost, sshPort, isSSH := sshGitTarget(req.GetGitUrl())
	key, pinned := req.GetDeployKey(), req.GetGitHostKey()
	if isSSH != (len(key) > 0) || (len(key) > 0 && !validDeployKey(key)) || (pinned != "" && (!isSSH || !validHostKey(pinned))) {
		return errInvalidApp
	}
	e, err := s.appUser(acct, uid)
	if err != nil {
		return err
	}
	if _, busy := buildLocks.LoadOrStore(acct, true); busy {
		return errBuildBusy
	}
	defer buildLocks.Delete(acct)

	ctx, cancel := context.WithTimeout(stream.Context(), buildTimeout)
	defer cancel()
	imageID, err := s.docker.imageID(ctx, rt.image)
	if err != nil {
		return dockerFailure(err, "inspect image")
	}
	if err := s.docker.ensureNetwork(ctx, networkName(acct), map[string]string{labelAccount: acct}); err != nil {
		return dockerFailure(err, "ensure network")
	}
	cname := buildContainer(rid)
	spec := ctrSpec{
		Name: cname, ImageRef: rt.image, ImageID: imageID, User: userSpec(e),
		Network: networkName(acct), MemoryBytes: buildMemoryBytes, NanoCPUs: buildNanoCPUs, Pids: buildPids,
		Binds:       s.appBinds(acct),
		Tmpfs:       map[string]string{"/tmp": "rw,nosuid,nodev,size=512m,mode=1777"},
		ReadOnly:    true,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		// The container only waits; every step is an exec with its own
		// argv. It ends by itself after the build's time budget.
		Entrypoint: []string{"/usr/bin/sleep"},
		Cmd:        []string{strconv.Itoa(int(buildTimeout/time.Second) + 60)},
		NoRestart:  true,
		Labels:     map[string]string{labelAccount: acct, labelApp: appID, labelRelease: rid, labelKind: "build"},
	}
	cleanup := context.WithoutCancel(ctx)
	if _, err := s.docker.remove(ctx, cname); err != nil {
		return dockerFailure(err, "remove old build container")
	}
	if err := s.docker.create(ctx, spec); err != nil {
		return dockerFailure(err, "create build container")
	}
	defer func() {
		rctx, rcancel := context.WithTimeout(cleanup, time.Minute)
		defer rcancel()
		_, _ = s.docker.remove(rctx, cname)
	}()
	if err := s.docker.start(ctx, cname); err != nil {
		return dockerFailure(err, "start build container")
	}

	user := userSpec(e)
	dir := releaseDir(name, rid)
	lines := 0
	send := func(l *agentv1.BuildLine) error {
		return stream.Send(&agentv1.BuildReleaseResponse{Item: &agentv1.BuildReleaseResponse_Line{Line: l}})
	}
	info := func(step agentv1.BuildStep, text string) error {
		return send(&agentv1.BuildLine{Step: step, Text: text})
	}
	run := func(step agentv1.BuildStep, cmd, env []string, workDir string) (int, error) {
		out := &lineSink{send: send, step: step, count: &lines}
		errw := &lineSink{send: send, step: step, stderr: true, count: &lines}
		code, err := s.docker.execStream(ctx, cname, execSpec{User: user, Cmd: cmd, Env: env, WorkDir: workDir}, out, errw)
		out.flush()
		errw.flush()
		if err == nil {
			err = errors.Join(out.err, errw.err)
		}
		return code, err
	}
	failed := true
	defer func() {
		if !failed {
			return
		}
		// Leave no half-built release behind (as the account, inside the
		// container, so nothing on the host follows the customer's links).
		rctx, rcancel := context.WithTimeout(cleanup, 2*time.Minute)
		defer rcancel()
		_, _ = s.docker.exec(rctx, cname, execSpec{User: user, Cmd: []string{"rm", "-rf", "--", dir}, MaxStdout: 1024, MaxStderr: 1024})
	}()
	timedOut := func(err error) error {
		if ctx.Err() != nil {
			return errBuildTimeout
		}
		return err
	}

	// 1. Clone, with only HTTPS allowed and no configuration of the
	// customer's own taking part (HOME is the empty /tmp).
	gitEnv := []string{"HOME=/tmp", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ASKPASS=/bin/false"}
	git := []string{"git", "-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "credential.helper=", "-c", "core.hooksPath=/dev/null"}
	hostSeen := ""
	if isSSH {
		// The deploy key and known host go to a private folder in the build
		// container's tmpfs, as the account, and are removed before any of
		// the customer's commands run (dropKey below, also on failure).
		git = append(git, "-c", "protocol.ssh.allow=always")
		gitEnv = append(gitEnv, "GIT_SSH_COMMAND="+gitSSHCommand(pinned != ""), "GIT_SSH_VARIANT=ssh")
		if err := s.writeGitSSH(ctx, cname, user, key, knownHostLine(sshHost, sshPort, pinned)); err != nil {
			return timedOut(err)
		}
		if pinned == "" {
			_ = info(agentv1.BuildStep_BUILD_STEP_CLONE, "First SSH connection to "+sshHost+": its host key will be pinned for later deploys")
		}
	}
	dropKey := func() {
		if isSSH {
			rctx, rcancel := context.WithTimeout(cleanup, time.Minute)
			defer rcancel()
			_, _ = s.docker.exec(rctx, cname, execSpec{User: user, Cmd: []string{"rm", "-rf", "--", gitSSHDir}, MaxStdout: 1024, MaxStderr: 1024})
		}
	}
	defer dropKey()
	if code, err := run(agentv1.BuildStep_BUILD_STEP_CLONE, []string{"mkdir", "-p", "--", dir}, nil, ctrHome); err != nil || code != 0 {
		_ = info(agentv1.BuildStep_BUILD_STEP_CLONE, "Could not create the release folder apps/"+name+"/releases/ (is apps/ a file or a link?)")
		return timedOut(errCloneFailed)
	}
	if err := info(agentv1.BuildStep_BUILD_STEP_CLONE, "Cloning "+req.GetGitUrl()+" (branch "+req.GetGitBranch()+")"); err != nil {
		return err
	}
	clone := append(slices.Clone(git), "clone", "--quiet", "--single-branch", "--no-tags", "--branch", req.GetGitBranch())
	if commit == "" {
		clone = append(clone, "--depth", "1")
	} else {
		clone = append(clone, "--filter=blob:none", "--no-checkout")
	}
	clone = append(clone, "--", req.GetGitUrl(), ".")
	if code, err := run(agentv1.BuildStep_BUILD_STEP_CLONE, clone, gitEnv, dir); err != nil || code != 0 {
		if err != nil && status.Code(err) == codes.Canceled {
			return err
		}
		return timedOut(errCloneFailed)
	}
	if commit != "" {
		co := append(slices.Clone(git), "checkout", "--quiet", "--detach", commit, "--")
		if code, err := run(agentv1.BuildStep_BUILD_STEP_CLONE, co, gitEnv, dir); err != nil || code != 0 {
			_ = info(agentv1.BuildStep_BUILD_STEP_CLONE, "Commit "+commit+" is not on branch "+req.GetGitBranch())
			return timedOut(errCloneFailed)
		}
	}
	head, err := s.docker.exec(ctx, cname, execSpec{
		User: user, Cmd: append(slices.Clone(git), "log", "-1", "--format=%H%n%s"), Env: gitEnv, WorkDir: dir,
		MaxStdout: 4096, MaxStderr: 4096,
	})
	if err != nil || head.ExitCode != 0 {
		return timedOut(errCloneFailed)
	}
	sha, subject, _ := strings.Cut(string(head.Stdout), "\n")
	sha = strings.TrimSpace(sha)
	if !commitRe.MatchString(sha) {
		return errCloneFailed
	}
	subject = truncUTF8(cleanLine([]byte(strings.TrimSpace(subject))), 200)
	if err := info(agentv1.BuildStep_BUILD_STEP_CLONE, "Commit "+sha[:12]+" "+subject); err != nil {
		return err
	}
	// The history is not part of the release.
	if code, err := run(agentv1.BuildStep_BUILD_STEP_CLONE, []string{"rm", "-rf", "--", dir + "/.git"}, nil, dir); err != nil || code != 0 {
		return timedOut(errCloneFailed)
	}
	if isSSH && pinned == "" {
		hostSeen = s.readHostKey(ctx, cname, user)
	}
	// Nothing after the clone needs the key.
	dropKey()

	// 2. Build and 3. release command: the customer's commands through the
	// image's fixed entry point. HOME is the account's home, so package
	// caches (~/.npm, ~/.cache/pip) survive between builds.
	cmdEnv := func(cmd string, defaults ...string) []string {
		return mergeEnv(
			append(slices.Clone(rt.buildEnv), defaults...),
			appEnv,
			[]string{"HOME=" + ctrHome, rt.versionEnv + "=" + req.GetRuntimeVersion(), "ORBIO_CMD=" + cmd},
		)
	}
	steps := []struct {
		step   agentv1.BuildStep
		cmd    string
		env    []string
		label  string
		failed error
	}{
		{agentv1.BuildStep_BUILD_STEP_BUILD, req.GetBuildCmd(), nil, "Build", errBuildFailed},
		{agentv1.BuildStep_BUILD_STEP_RELEASE, req.GetReleaseCmd(), rt.runEnv, "Release command", errReleaseFailed},
	}
	for _, st := range steps {
		if st.cmd == "" {
			continue
		}
		if err := info(st.step, st.label+": "+st.cmd); err != nil {
			return err
		}
		code, err := run(st.step, []string{appEntry}, cmdEnv(st.cmd, st.env...), dir)
		if err != nil {
			if status.Code(err) == codes.Canceled {
				return err
			}
			return timedOut(dockerFailure(err, "run "+strings.ToLower(st.label)))
		}
		if code != 0 {
			_ = info(st.step, fmt.Sprintf("%s exited with status %d", st.label, code))
			return timedOut(st.failed)
		}
	}
	failed = false
	return stream.Send(&agentv1.BuildReleaseResponse{Item: &agentv1.BuildReleaseResponse_Result{
		Result: &agentv1.BuildResult{CommitSha: sha, CommitMessage: subject, GitHostKey: hostSeen},
	}})
}

// StartAppRelease starts a release in a new container and checks it.
func (s *Service) StartAppRelease(ctx context.Context, req *agentv1.StartAppReleaseRequest) (*agentv1.StartAppReleaseResponse, error) {
	acct, uid, appID, name, err := s.validAppRef(req.GetApp())
	if err != nil {
		return nil, err
	}
	if err := s.appsReady(); err != nil {
		return nil, err
	}
	rid, port := req.GetReleaseId(), req.GetHostPort()
	hp := req.GetHealthPath()
	if hp == "" {
		hp = "/"
	}
	hh := req.GetHealthHost()
	if !uuidRe.MatchString(rid) || port < 1024 || port > 65535 || !ValidAppCommand(req.GetStartCmd(), true) || !healthRe.MatchString(hp) ||
		(hh != "" && !ValidHostname(hh)) {
		return nil, errInvalidApp
	}
	rt, err := s.checkRuntime(req.GetRuntime(), req.GetRuntimeVersion())
	if err != nil {
		return nil, err
	}
	appEnv, err := validEnv(req.GetEnv())
	if err != nil {
		return nil, err
	}
	e, err := s.appUser(acct, uid)
	if err != nil {
		return nil, err
	}
	// The folder must be there (a rollback to a pruned or deleted release):
	// otherwise Docker would create it, as root.
	err = s.inHome(ctx, req.GetApp().GetAccount(), func(r *os.Root) error {
		fi, err := r.Lstat("apps/" + name + "/releases/" + rid)
		if err != nil || !fi.IsDir() {
			return errReleaseMissing
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	imageID, err := s.docker.imageID(ctx, rt.image)
	if err != nil {
		return nil, dockerFailure(err, "inspect image")
	}
	if err := s.docker.ensureNetwork(ctx, networkName(acct), map[string]string{labelAccount: acct}); err != nil {
		return nil, dockerFailure(err, "ensure network")
	}
	lim := resolveLimits(req.GetLimits())
	cname := appContainer(rid, port)
	spec := ctrSpec{
		Name: cname, ImageRef: rt.image, ImageID: imageID, User: userSpec(e),
		Network: networkName(acct), HostPort: port,
		MemoryBytes: int64(lim.MemoryMB) << 20, NanoCPUs: int64(lim.CPUMillis) * 1_000_000, Pids: int64(lim.Pids),
		Binds:       s.appBinds(acct),
		Tmpfs:       map[string]string{"/tmp": "rw,nosuid,nodev,size=256m,mode=1777"},
		ReadOnly:    true,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		Env: mergeEnv(rt.runEnv, appEnv, []string{
			"HOME=" + ctrHome, "PORT=8080",
			rt.versionEnv + "=" + req.GetRuntimeVersion(), "ORBIO_CMD=" + req.GetStartCmd(),
		}),
		WorkDir:  releaseDir(name, rid),
		LogFiles: 5, // 10 MB × 5 per container (P2-D9)
		Labels: map[string]string{
			labelAccount: acct, labelApp: appID, labelRelease: rid, labelKind: "app",
			labelPort: strconv.FormatUint(uint64(port), 10),
		},
	}
	if _, err := s.docker.remove(ctx, cname); err != nil {
		return nil, dockerFailure(err, "remove old app container")
	}
	if err := s.docker.create(ctx, spec); err != nil {
		return nil, dockerFailure(err, "create app container")
	}
	if err := s.docker.start(ctx, cname); err != nil {
		_, _ = s.docker.remove(context.WithoutCancel(ctx), cname)
		return nil, dockerFailure(err, "start app container")
	}
	reason := s.waitHealthy(ctx, cname, port, hp, hh)
	if reason == "" {
		return &agentv1.StartAppReleaseResponse{Healthy: true}, nil
	}
	out := &agentv1.StartAppReleaseResponse{Reason: reason}
	if b, err := s.docker.logTail(context.WithoutCancel(ctx), cname, logTailLines); err == nil {
		for l := range bytes.SplitSeq(b, []byte("\n")) {
			if t := cleanLine(l); t != "" {
				out.LogTail = append(out.LogTail, truncUTF8(t, maxBuildLine))
			}
		}
	}
	_, _ = s.docker.remove(context.WithoutCancel(ctx), cname)
	return out, nil
}

// healthGet is replaced in tests.
var healthGet = func(ctx context.Context, u, host string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	if host != "" {
		req.Host = host
	}
	// As through Caddy, which always speaks HTTPS to visitors: an app that
	// redirects plain HTTP still answers its health check.
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("User-Agent", "orbiopanel-health")
	c := &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

// healthEvery is the pause between health checks (shorter in tests).
var healthEvery = time.Second

// waitHealthy polls the app until it answers 2xx/3xx; "" when healthy,
// otherwise why not.
func (s *Service) waitHealthy(ctx context.Context, cname string, port uint32, hp, host string) string {
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	u := "http://127.0.0.1:" + strconv.FormatUint(uint64(port), 10) + hp
	last := "timeout"
	for {
		st, err := s.docker.inspect(ctx, cname)
		if err == nil && (!st.Exists || st.State == "exited" || st.State == "dead") {
			return "exited"
		}
		if code, err := healthGet(ctx, u, host); err == nil {
			if code >= 200 && code < 400 {
				return ""
			}
			last = "status " + strconv.Itoa(code)
		}
		select {
		case <-ctx.Done():
			return last
		case <-time.After(healthEvery):
		}
	}
}

// StopApp removes the app's containers but the kept release's.
func (s *Service) StopApp(ctx context.Context, req *agentv1.StopAppRequest) (*agentv1.StopAppResponse, error) {
	_, _, appID, _, err := s.validAppRef(req.GetApp())
	if err != nil {
		return nil, err
	}
	keep, keepPort := req.GetKeepReleaseId(), req.GetKeepPort()
	if (keep != "" && !uuidRe.MatchString(keep)) || keepPort > 65535 || (keepPort != 0 && keep == "") {
		return nil, errInvalidApp
	}
	if s.docker == nil {
		return nil, errAppsUnavailable
	}
	n, err := s.removeAppContainers(ctx, appID, keep, keepPort)
	if err != nil {
		return nil, err
	}
	return &agentv1.StopAppResponse{Removed: n}, nil
}

func (s *Service) removeAppContainers(ctx context.Context, appID, keep string, keepPort uint32) (uint32, error) {
	list, err := s.docker.listLabeled(ctx, labelApp, appID)
	if err != nil {
		return 0, dockerFailure(err, "list app containers")
	}
	var n uint32
	for _, c := range list {
		if keep != "" && c.Labels[labelRelease] == keep && c.Labels[labelKind] == "app" &&
			(keepPort == 0 || c.Labels[labelPort] == strconv.FormatUint(uint64(keepPort), 10)) {
			continue
		}
		ok, err := s.docker.remove(ctx, c.Name)
		if err != nil {
			return n, dockerFailure(err, "remove app container")
		}
		if ok {
			n++
		}
	}
	return n, nil
}

// RemoveApp removes the app's containers and its folder in the home.
func (s *Service) RemoveApp(ctx context.Context, req *agentv1.RemoveAppRequest) (*agentv1.RemoveAppResponse, error) {
	_, _, appID, name, err := s.validAppRef(req.GetApp())
	if err != nil {
		return nil, err
	}
	if s.docker == nil {
		return nil, errAppsUnavailable
	}
	n, err := s.removeAppContainers(ctx, appID, "", 0)
	if err != nil {
		return nil, err
	}
	removed := n > 0
	err = s.inHome(ctx, req.GetApp().GetAccount(), func(r *os.Root) error {
		rel := "apps/" + name
		if _, err := r.Lstat(rel); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		removed = true
		return r.RemoveAll(rel)
	})
	if err != nil {
		return nil, err
	}
	return &agentv1.RemoveAppResponse{Removed: removed}, nil
}

// PruneReleases removes the app's release folders that are not kept.
func (s *Service) PruneReleases(ctx context.Context, req *agentv1.PruneReleasesRequest) (*agentv1.PruneReleasesResponse, error) {
	_, _, _, name, err := s.validAppRef(req.GetApp())
	if err != nil {
		return nil, err
	}
	keep := req.GetKeep()
	if len(keep) > 1000 {
		return nil, errInvalidApp
	}
	for _, k := range keep {
		if !uuidRe.MatchString(k) {
			return nil, errInvalidApp
		}
	}
	var removed uint32
	err = s.inHome(ctx, req.GetApp().GetAccount(), func(r *os.Root) error {
		dir := "apps/" + name + "/releases"
		fi, err := r.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return nil // a link or a file the customer put there: not ours
		}
		f, err := r.Open(dir)
		if err != nil {
			return err
		}
		names, err := f.Readdirnames(-1)
		_ = f.Close()
		if err != nil {
			return err
		}
		for _, n := range names {
			if !uuidRe.MatchString(n) || slices.Contains(keep, n) {
				continue
			}
			if err := r.RemoveAll(dir + "/" + n); err != nil {
				return err
			}
			removed++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &agentv1.PruneReleasesResponse{Removed: removed}, nil
}

// setAppsRunning stops (suspended) or starts the account's app containers.
func (s *Service) setAppsRunning(ctx context.Context, acct string, run bool) error {
	list, err := s.docker.listLabeled(ctx, labelAccount, acct)
	if err != nil {
		return dockerFailure(err, "list app containers")
	}
	for _, c := range list {
		if c.Labels[labelKind] != "app" {
			continue
		}
		switch {
		case run && c.State != "running":
			err = s.docker.start(ctx, c.Name)
		case !run && c.State == "running":
			err = s.docker.stop(ctx, c.Name)
		}
		if err != nil {
			return dockerFailure(err, "change app container")
		}
	}
	return nil
}

// removeAccountApps removes every app and build container of an account.
func (s *Service) removeAccountApps(ctx context.Context, acct string) (bool, error) {
	list, err := s.docker.listLabeled(ctx, labelAccount, acct)
	if err != nil {
		return false, dockerFailure(err, "list app containers")
	}
	found := false
	for _, c := range list {
		if c.Labels[labelKind] == "" {
			continue // the site container
		}
		ok, err := s.docker.remove(ctx, c.Name)
		if err != nil {
			return found, dockerFailure(err, "remove app container")
		}
		found = found || ok
	}
	return found, nil
}

// maxLogTail bounds the lines AppLogs sends from before the request.
const maxLogTail = 1000

var errAppNotRunning = status.Error(codes.NotFound, "app_not_running")

// appCtrRe matches app container names: orbio-app-<release id>-<port>.
var appCtrRe = regexp.MustCompile(`^orbio-app-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}-[0-9]{4,5}$`)

// logSink turns Docker's timestamped output into sanitised lines.
type logSink struct {
	send   func(*agentv1.AppLogsResponse) error
	stderr bool
	buf    []byte
	err    error
}

func (l *logSink) Write(p []byte) (int, error) {
	if l.err != nil {
		return 0, l.err
	}
	for _, c := range p {
		if c == '\n' {
			l.flush()
			continue
		}
		l.buf = append(l.buf, c)
		if len(l.buf) >= maxBuildLine+64 {
			l.flush()
		}
	}
	return len(p), l.err
}

func (l *logSink) flush() {
	if len(l.buf) == 0 || l.err != nil {
		l.buf = l.buf[:0]
		return
	}
	line := l.buf
	var at int64
	// Docker puts an RFC 3339 time and a space before each line.
	if i := bytes.IndexByte(line, ' '); i > 0 && i < 40 {
		if t, err := time.Parse(time.RFC3339Nano, string(line[:i])); err == nil {
			at, line = t.UnixNano(), line[i+1:]
		}
	}
	text := truncUTF8(cleanLine(line), maxBuildLine)
	l.buf = l.buf[:0]
	if text == "" {
		return
	}
	l.err = l.send(&agentv1.AppLogsResponse{Stderr: l.stderr, Text: text, UnixNano: at})
}

// AppLogs streams the output of one of the app's containers.
func (s *Service) AppLogs(req *agentv1.AppLogsRequest, stream grpc.ServerStreamingServer[agentv1.AppLogsResponse]) error {
	_, _, appID, _, err := s.validAppRef(req.GetApp())
	if err != nil {
		return err
	}
	rid, port, tail := req.GetReleaseId(), req.GetPort(), req.GetTail()
	if !uuidRe.MatchString(rid) || port < 1024 || port > 65535 || tail > maxLogTail {
		return errInvalidApp
	}
	if s.docker == nil {
		return errAppsUnavailable
	}
	ctx := stream.Context()
	// Only a container of this app, so a request cannot read another's.
	list, err := s.docker.listLabeled(ctx, labelApp, appID)
	if err != nil {
		return dockerFailure(err, "list app containers")
	}
	name := appContainer(rid, port)
	found := false
	for _, c := range list {
		if c.Name == name && c.Labels[labelKind] == "app" && c.Labels[labelRelease] == rid {
			found = true
		}
	}
	if !found {
		return errAppNotRunning
	}
	if req.GetFollow() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Hour)
		defer cancel()
	}
	var mu sync.Mutex
	send := func(m *agentv1.AppLogsResponse) error {
		mu.Lock()
		defer mu.Unlock()
		return stream.Send(m)
	}
	out := &logSink{send: send}
	errw := &logSink{send: send, stderr: true}
	err = s.docker.logStream(ctx, name, int(tail), req.GetFollow(), out, errw)
	out.flush()
	errw.flush()
	if e := errors.Join(out.err, errw.err); e != nil {
		return e
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil // the caller left, or the hour is up
		}
		return dockerFailure(err, "read app logs")
	}
	return nil
}

// gitSSHDir holds the deploy key and known host inside a build container.
const gitSSHDir = "/tmp/.orbio-git"

// gitSSHCommand is ssh for Git: only the deploy key, no configuration, agent,
// proxy or local commands, no prompts, and the pinned host key (or the
// first one seen, recorded, when nothing is pinned yet).
func gitSSHCommand(pinned bool) string {
	check := "accept-new"
	if pinned {
		check = "yes"
	}
	return "ssh -F /dev/null -i " + gitSSHDir + "/id -o IdentitiesOnly=yes -o IdentityAgent=none -o BatchMode=yes" +
		" -o UserKnownHostsFile=" + gitSSHDir + "/known_hosts -o GlobalKnownHostsFile=/dev/null" +
		" -o StrictHostKeyChecking=" + check + " -o HashKnownHosts=no -o UpdateHostKeys=no" +
		" -o ProxyCommand=none -o ProxyJump=none -o PermitLocalCommand=no -o ForwardAgent=no -o ForwardX11=no" +
		" -o ConnectTimeout=20 -o ServerAliveInterval=15"
}

// knownHostLine is the known_hosts entry for a pinned key ("" if none).
func knownHostLine(host string, port int, key string) string {
	if key == "" {
		return ""
	}
	h := strings.ToLower(host)
	if port != 22 {
		h = "[" + h + "]:" + strconv.Itoa(port)
	}
	return h + " " + key + "\n"
}

// validDeployKey checks that a key looks like an OpenSSH private key: the
// agent passes it to ssh only, but nothing else belongs in the file.
func validDeployKey(k []byte) bool {
	if len(k) > 8192 || !bytes.HasPrefix(k, []byte(deployKeyPEM)) || !bytes.HasSuffix(bytes.TrimRight(k, "\n"), []byte("-----END OPENSSH PRIVATE KEY-----")) {
		return false
	}
	for _, c := range k {
		if (c < 0x20 && c != '\n') || c >= 0x7f {
			return false
		}
	}
	return true
}

// writeGitSSH puts the key (0600) and the known host into gitSSHDir as the
// account. The commands are fixed; the key arrives on stdin.
func (s *Service) writeGitSSH(ctx context.Context, cname, user string, key []byte, known string) error {
	steps := []execSpec{
		{User: user, Cmd: []string{"mkdir", "-m", "700", "--", gitSSHDir}},
		{User: user, Cmd: []string{"sh", "-c", "umask 077 && exec cat > " + gitSSHDir + "/id"}, Stdin: key},
		{User: user, Cmd: []string{"sh", "-c", "umask 077 && exec cat > " + gitSSHDir + "/known_hosts"}, Stdin: []byte(known)},
	}
	for _, st := range steps {
		st.MaxStdout, st.MaxStderr = 1024, 1024
		res, err := s.docker.exec(ctx, cname, st)
		if err != nil {
			return dockerFailure(err, "prepare deploy key")
		}
		if res.ExitCode != 0 {
			return errCloneFailed
		}
	}
	return nil
}

// readHostKey returns the host key ssh recorded on the first connection
// ("<type> <base64>"), or "" if there is none that looks right.
func (s *Service) readHostKey(ctx context.Context, cname, user string) string {
	res, err := s.docker.exec(ctx, cname, execSpec{User: user, Cmd: []string{"cat", "--", gitSSHDir + "/known_hosts"}, MaxStdout: 8192, MaxStderr: 1024})
	if err != nil || res.ExitCode != 0 {
		return ""
	}
	for l := range strings.SplitSeq(string(res.Stdout), "\n") {
		f := strings.Fields(l)
		if len(f) >= 3 {
			if k := f[1] + " " + f[2]; validHostKey(k) {
				return k
			}
		}
	}
	return ""
}

// validHostKey checks a host key as "<type> <base64>", at most 2 KiB.
func validHostKey(k string) bool { return len(k) <= 2048 && hostKeyRe.MatchString(k) }
