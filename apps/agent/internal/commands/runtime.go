package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// RuntimeConfig says how account containers are built. An empty Image means
// the runtime is not configured and runtime commands refuse.
type RuntimeConfig struct {
	// Root holds one root-owned directory per account with its server config,
	// mounted read-only into the container. Absolute.
	Root string
	// Image is the site image reference (a digest in production).
	Image string
	// PHPVersions the image offers, e.g. "8.4". Must match the image's
	// PHP_VERSIONS build argument.
	PHPVersions []string
	// NodeImage is the Node.js app image (PLAN P2-D2); empty turns apps off.
	NodeImage string
	// NodeVersions the app image offers, e.g. "24" (its node-versions label).
	NodeVersions []string
	// PythonImage is the Python app image; empty turns Python apps off.
	PythonImage string
	// PythonVersions the Python image offers, e.g. "3.13" (its
	// python-versions label).
	PythonVersions []string
	// RubyImage is the Ruby app image; empty turns Ruby apps off.
	RubyImage string
	// RubyVersions the Ruby image offers, e.g. "3.4" (its ruby-versions
	// label).
	RubyVersions []string
}

// appRuntime is what differs between the app runtimes (PLAN P2-D2).
type appRuntime struct {
	image    string
	versions []string
	// versionEnv names the variable the image's entry point reads.
	versionEnv string
	// buildEnv and runEnv are defaults the app's own variables override.
	buildEnv, runEnv []string
}

// appRuntime returns the runtime's settings; ok is false for an unknown
// runtime or one without an image.
func (c RuntimeConfig) appRuntime(name string) (appRuntime, bool) {
	var rt appRuntime
	switch name {
	case "node":
		rt = appRuntime{
			image: c.NodeImage, versions: c.NodeVersions, versionEnv: "ORBIO_NODE_VERSION",
			buildEnv: []string{"CI=true", "npm_config_update_notifier=false", "COREPACK_ENABLE_DOWNLOAD_PROMPT=0"},
			runEnv:   []string{"NODE_ENV=production"},
		}
	case "python":
		// Output unbuffered, so logs arrive as they are written; gunicorn and
		// uvicorn trust X-Forwarded-Proto from Caddy (the app's port is
		// published on 127.0.0.1 only), so HTTPS redirects do not loop.
		rt = appRuntime{
			image: c.PythonImage, versions: c.PythonVersions, versionEnv: "ORBIO_PYTHON_VERSION",
			buildEnv: []string{"CI=true", "PYTHONUNBUFFERED=1"},
			runEnv:   []string{"PYTHONUNBUFFERED=1", "FORWARDED_ALLOW_IPS=*"},
		}
	case "ruby":
		// Production mode for Rack and Rails; a build can precompile assets
		// without the app's secret (Rails' SECRET_KEY_BASE_DUMMY).
		prod := []string{"RACK_ENV=production", "RAILS_ENV=production", "RAILS_LOG_TO_STDOUT=1"}
		rt = appRuntime{
			image: c.RubyImage, versions: c.RubyVersions, versionEnv: "ORBIO_RUBY_VERSION",
			buildEnv: append([]string{"CI=true", "SECRET_KEY_BASE_DUMMY=1"}, prod...),
			runEnv:   prod,
		}
	default:
		return appRuntime{}, false
	}
	return rt, rt.image != ""
}

// appsConfigured reports whether any app image is set.
func (c RuntimeConfig) appsConfigured() bool {
	return c.NodeImage != "" || c.PythonImage != "" || c.RubyImage != ""
}

// DefaultRuntimeRoot is the production location of runtime config.
const DefaultRuntimeRoot = "/srv/orbiopanel/runtime"

// Label keys on containers and networks the agent manages.
const (
	labelAccount = "org.orbiopanel.account"
	labelSpec    = "org.orbiopanel.spec"
	labelImage   = "org.orbiopanel.image"
)

// Limits on what one request may ask for.
const (
	maxVhosts         = 200
	maxDomainsPerHost = 100
	maxDocRootLen     = 255
	maxDocRootDepth   = 16
)

// Defaults and bounds for container resources.
var (
	defaultLimits = limits{MemoryMB: 1024, CPUMillis: 1000, Pids: 512}
	minLimits     = limits{MemoryMB: 128, CPUMillis: 100, Pids: 64}
	maxLimits     = limits{MemoryMB: 65536, CPUMillis: 64000, Pids: 32768}
)

var (
	errRuntimeUnavailable = status.Error(codes.FailedPrecondition, "runtime_unavailable")
	errInvalidRuntime     = status.Error(codes.InvalidArgument, "invalid_runtime_request")
	errPortInUse          = status.Error(codes.FailedPrecondition, "port_in_use")
	errNetworkPoolFull    = status.Error(codes.ResourceExhausted, "network_pool_exhausted")
)

// dockerOps is everything the runtime commands ask of Docker. The real
// implementation (runtime_docker.go) uses the Engine API; tests use a fake.
type dockerOps interface {
	// imageID resolves a reference to the local image ID; errImageMissing if
	// the image is not present (the agent never pulls on its own).
	imageID(ctx context.Context, ref string) (string, error)
	inspect(ctx context.Context, name string) (ctrState, error)
	create(ctx context.Context, spec ctrSpec) error
	start(ctx context.Context, name string) error
	stop(ctx context.Context, name string) error
	// remove force-removes a container; false if it did not exist.
	remove(ctx context.Context, name string) (bool, error)
	ensureNetwork(ctx context.Context, name string, labels map[string]string) error
	// removeNetwork returns false if it did not exist.
	removeNetwork(ctx context.Context, name string) (bool, error)
	// states maps account name to container state for every managed container.
	states(ctx context.Context) (map[string]string, error)
	// exec runs a command in a running container and waits for it. Output
	// past the spec's caps is dropped (Truncated is set).
	exec(ctx context.Context, name string, spec execSpec) (execResult, error)
	// tty starts an interactive command with a terminal in a running
	// container. The caller must Close it.
	tty(ctx context.Context, name string, spec ttySpec) (ttyConn, error)
	// usage returns one-shot stats of every running managed container.
	usage(ctx context.Context) ([]ctrUsage, error)
	// execStream runs a command in a running container, copying its output
	// to stdout and stderr as it comes, and returns its exit code.
	execStream(ctx context.Context, name string, spec execSpec, stdout, stderr io.Writer) (int, error)
	// logTail returns the last lines of a container's output.
	logTail(ctx context.Context, name string, lines int) ([]byte, error)
	// listLabeled lists every container (running or not) with label key=value.
	listLabeled(ctx context.Context, key, value string) ([]ctrInfo, error)
	// logStream copies a container's output with Docker's timestamps: the
	// last tail lines, then, with follow, new ones until it stops.
	logStream(ctx context.Context, name string, tail int, follow bool, stdout, stderr io.Writer) error
}

// ctrInfo is one container found by listLabeled.
type ctrInfo struct {
	Name   string
	State  string
	Labels map[string]string
}

// execSpec is one command run inside an account container.
type execSpec struct {
	User    string // "uid:gid"; never empty (the image's default is not trusted)
	Cmd     []string
	Env     []string
	WorkDir string
	Stdin   []byte // written, then closed; nil attaches no stdin
	// MaxStdout and MaxStderr cap what is kept of each stream.
	MaxStdout, MaxStderr int
}

type execResult struct {
	ExitCode       int
	Stdout, Stderr []byte
	Truncated      bool
}

var errImageMissing = status.Error(codes.FailedPrecondition, "runtime_image_missing")

// ctrState is what inspect reports. Exists is false when there is no container.
type ctrState struct {
	Exists bool
	State  string
	Labels map[string]string
}

type bindMount struct {
	Source, Target string
	ReadOnly       bool
}

// ctrSpec is the complete description of an account container. Every field
// is part of the spec hash, so changing any of them recreates the container.
type ctrSpec struct {
	Name        string            `json:"name"`
	ImageRef    string            `json:"image_ref"`
	ImageID     string            `json:"image_id"`
	User        string            `json:"user"`
	Network     string            `json:"network"`
	HostPort    uint32            `json:"host_port"`
	MemoryBytes int64             `json:"memory_bytes"`
	NanoCPUs    int64             `json:"nano_cpus"`
	Pids        int64             `json:"pids"`
	Binds       []bindMount       `json:"binds"`
	Tmpfs       map[string]string `json:"tmpfs"`
	ReadOnly    bool              `json:"read_only"`
	CapDrop     []string          `json:"cap_drop"`
	SecurityOpt []string          `json:"security_opt"`
	ConfigHash  string            `json:"config_hash"`
	// App and build containers only (empty for the site container, so its
	// spec hash is unchanged): the image's entry point and command
	// replaced, environment, working directory, and no restart policy.
	Entrypoint []string `json:"entrypoint,omitempty"`
	Cmd        []string `json:"cmd,omitempty"`
	Env        []string `json:"env,omitempty"`
	WorkDir    string   `json:"work_dir,omitempty"`
	NoRestart  bool     `json:"no_restart,omitempty"`
	// LogFiles is how many 10 MB log files Docker keeps (default 3).
	LogFiles int `json:"log_files,omitempty"`
	// Labels are set on the container but not hashed (they carry the hash).
	Labels map[string]string `json:"-"`
}

func (s ctrSpec) hash() string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err) // plain struct; cannot fail
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func containerName(account string) string { return "orbio-" + account }
func networkName(account string) string   { return "orbio-net-" + account }

type limits struct{ MemoryMB, CPUMillis, Pids uint32 }

func clampLimit(v, def, lo, hi uint32) uint32 {
	if v == 0 {
		return def
	}
	return min(max(v, lo), hi)
}

func resolveLimits(l *agentv1.RuntimeLimits) limits {
	return limits{
		MemoryMB:  clampLimit(l.GetMemoryMb(), defaultLimits.MemoryMB, minLimits.MemoryMB, maxLimits.MemoryMB),
		CPUMillis: clampLimit(l.GetCpuMillis(), defaultLimits.CPUMillis, minLimits.CPUMillis, maxLimits.CPUMillis),
		Pids:      clampLimit(l.GetPids(), defaultLimits.Pids, minLimits.Pids, maxLimits.Pids),
	}
}

var (
	hostLabelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	uuidRe      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	segmentRe   = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	phpVerRe    = regexp.MustCompile(`^[0-9]\.[0-9]$`)
)

// ValidHostname reports whether h is a lower-case ASCII DNS name with at
// least two labels and no wildcard. Anything else could break out of the
// OpenLiteSpeed config line it is written into.
func ValidHostname(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	labels := strings.Split(h, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if !hostLabelRe.MatchString(l) {
			return false
		}
	}
	// The last label (TLD) is never all digits, so an IPv4 address is refused.
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
}

// ValidDocRoot reports whether p is a safe relative path inside the home.
func ValidDocRoot(p string) bool {
	if p == "" || len(p) > maxDocRootLen || strings.HasPrefix(p, "/") {
		return false
	}
	segs := strings.Split(p, "/")
	if len(segs) > maxDocRootDepth {
		return false
	}
	for _, s := range segs {
		if s == "." || s == ".." || !segmentRe.MatchString(s) {
			return false
		}
	}
	return path.Clean(p) == p
}

// ParsePHPVersions parses the agent's --php-versions flag ("8.3,8.4").
func ParsePHPVersions(s string) ([]string, error) {
	var out []string
	for v := range strings.SplitSeq(s, ",") {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if !phpVerRe.MatchString(v) {
			return nil, fmt.Errorf("invalid PHP version %q (want e.g. 8.4)", v)
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

var nodeVerRe = regexp.MustCompile(`^[1-9][0-9]$`)

// ParseNodeVersions parses a comma-separated list of Node.js major versions.
func ParseNodeVersions(s string) ([]string, error) {
	var out []string
	for v := range strings.SplitSeq(s, ",") {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if !nodeVerRe.MatchString(v) {
			return nil, fmt.Errorf("invalid Node.js version %q (want a major version, e.g. 24)", v)
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

var pythonVerRe = regexp.MustCompile(`^3\.[0-9]{1,2}$`)

// ParsePythonVersions parses a comma-separated list of Python versions
// ("3.13").
func ParsePythonVersions(s string) ([]string, error) {
	var out []string
	for v := range strings.SplitSeq(s, ",") {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if !pythonVerRe.MatchString(v) {
			return nil, fmt.Errorf("invalid Python version %q (want e.g. 3.13)", v)
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

var rubyVerRe = regexp.MustCompile(`^[34]\.[0-9]$`)

// ParseRubyVersions parses a comma-separated list of Ruby versions ("3.4").
func ParseRubyVersions(s string) ([]string, error) {
	var out []string
	for v := range strings.SplitSeq(s, ",") {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if !rubyVerRe.MatchString(v) {
			return nil, fmt.Errorf("invalid Ruby version %q (want e.g. 3.4)", v)
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

// phpTag turns "8.4" into "84", the lsphp package suffix.
func phpTag(v string) string { return strings.ReplaceAll(v, ".", "") }

// vhostName is the OpenLiteSpeed name for a site id.
func vhostName(id string) string { return "s" + strings.ReplaceAll(id, "-", "") }

type vhost struct {
	Name    string
	Domains []string
	DocRoot string
	PHP     string // "84", or "" for static only
}

// checkVhosts validates the request's sites against the agent's own rules.
// The API validates the same things; this is the second line of defence.
func (s *Service) checkVhosts(in []*agentv1.Vhost) ([]vhost, error) {
	if len(in) > maxVhosts {
		return nil, errInvalidRuntime
	}
	seenID := map[string]bool{}
	seenHost := map[string]bool{}
	out := make([]vhost, 0, len(in))
	for _, v := range in {
		id := v.GetId()
		if !uuidRe.MatchString(id) || seenID[id] {
			return nil, errInvalidRuntime
		}
		seenID[id] = true
		if len(v.GetDomains()) == 0 || len(v.GetDomains()) > maxDomainsPerHost {
			return nil, errInvalidRuntime
		}
		for _, d := range v.GetDomains() {
			if !ValidHostname(d) || seenHost[d] {
				return nil, errInvalidRuntime
			}
			seenHost[d] = true
		}
		if !ValidDocRoot(v.GetDocRoot()) {
			return nil, errInvalidRuntime
		}
		php := ""
		if pv := v.GetPhpVersion(); pv != "" {
			if !slices.Contains(s.Runtime.PHPVersions, pv) {
				return nil, errInvalidRuntime
			}
			php = phpTag(pv)
		}
		out = append(out, vhost{Name: vhostName(id), Domains: slices.Clone(v.GetDomains()), DocRoot: v.GetDocRoot(), PHP: php})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Paths inside the container.
const (
	ctrHome      = "/home/site"
	ctrConfigDir = "/etc/orbio/ols"
)

// renderRuntimeFiles produces every file the container reads, keyed by path
// relative to the account's runtime directory. Output is deterministic.
func renderRuntimeFiles(uid, gid uint32, vhosts []vhost, lim limits) map[string][]byte {
	files := map[string][]byte{}

	// /etc/passwd and /etc/group inside the container: OpenLiteSpeed needs a
	// name for its uid. "lsadm" is the name its start-up looks for.
	files["passwd"] = fmt.Appendf(nil,
		"root:x:0:0:root:/root:/usr/sbin/nologin\n"+
			"nobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin\n"+
			"site:x:%d:%d:site:%s:/usr/sbin/nologin\n"+
			"lsadm:x:%d:%d:site:%s:/usr/sbin/nologin\n", uid, gid, ctrHome, uid, gid, ctrHome)
	files["group"] = fmt.Appendf(nil, "root:x:0:\nnogroup:x:65534:\nsite:x:%d:lsadm\n", gid)

	var used []string
	for _, v := range vhosts {
		if v.PHP != "" && !slices.Contains(used, v.PHP) {
			used = append(used, v.PHP)
		}
	}
	sort.Strings(used)

	// PHP workers: about one per 64 MB of the account's memory, shared by the
	// versions in use, at least 2 each.
	var workers strings.Builder
	if n := len(used); n > 0 {
		per := max(2, min(int(lim.MemoryMB/64), 64)/n)
		for _, v := range used {
			fmt.Fprintf(&workers, "%s %d\n", v, per)
		}
	}
	files["ols/php-workers"] = []byte(workers.String())

	// useIpInProxyHeader 1 takes the client address from X-Forwarded-For.
	// Only processes on the host can reach the container's loopback-published
	// port (other containers cannot), and Caddy, the one that does, replaces
	// any X-Forwarded-For a visitor sends with the visitor's real address.
	var c strings.Builder
	c.WriteString(`# Written by the Orbiopanel agent. Do not edit: changes are overwritten.
serverName                orbio
user                      site
group                     site
priority                  0
inMemBufSize              32M
swappingDir               /tmp/lshttpd/swap
autoFix503                1
gracefulRestartTimeout    30
mime                      conf/mime.properties
showVersionNumber         0
enableIpGeo               0
useIpInProxyHeader        1

errorlog /home/site/logs/error.log {
  logLevel                WARN
  debugLevel              0
  rollingSize             10M
  keepDays                7
  enableStderrLog         1
}

indexFiles                index.php, index.html

# LiteSpeed's page cache (built in). Off unless the application asks for
# it with response headers, which only the LiteSpeed Cache plugin sends.
# Each vhost keeps its cache in the home (see the vhost files).
module cache {
  internal                1
  ls_enabled              1
  checkPrivateCache       1
  checkPublicCache        1
  maxCacheObjSize         10000000
  maxStaleAge             200
  qsCache                 1
  reqCookieCache          1
  respCookieCache         1
  ignoreReqCacheCtrl      1
  ignoreRespCacheCtrl     0
  enableCache             0
  expireInSeconds         3600
  enablePrivateCache      0
  privateExpireInSeconds  3600
  storagePath             /home/site/.lscache/default
}

tuning {
  maxConnections          1000
  maxSSLConnections       0
  connTimeout             300
  maxKeepAliveReq         1000
  keepAliveTimeout        5
  maxReqURLLen            32768
  maxReqHeaderSize        65536
  maxReqBodySize          2047M
  maxDynRespHeaderSize    32768
  maxDynRespSize          2047M
  enableGzipCompress      1
  enableBrCompress        0
}
`)
	for _, v := range used {
		fmt.Fprintf(&c, `
extprocessor lsphp%[1]s {
  type                    lsapi
  address                 uds://tmp/lsphp/%[1]s.sock
  maxConns                64
  initTimeout             60
  retryTimeout            0
  persistConn             1
  respBuffer              0
  autoStart               0
  backlog                 100
  instances               1
}
`, v)
	}
	for _, v := range vhosts {
		fmt.Fprintf(&c, `
virtualhost %[1]s {
  vhRoot                  %[2]s
  configFile              conf/vhosts/%[1]s.conf
  allowSymbolLink         1
  enableScript            1
  restrained              1
}
`, v.Name, ctrHome)
	}
	c.WriteString("\nlistener http {\n  address                 *:8080\n  secure                  0\n")
	for _, v := range vhosts {
		fmt.Fprintf(&c, "  map                     %s %s\n", v.Name, strings.Join(v.Domains, ", "))
	}
	c.WriteString("}\n")
	files["ols/httpd_config.conf"] = []byte(c.String())

	for _, v := range vhosts {
		var h strings.Builder
		fmt.Fprintf(&h, "# Written by the Orbiopanel agent. Do not edit: changes are overwritten.\n"+
			"docRoot                   %s/%s\nenableGzip                1\n\n"+
			"index {\n  useServer               0\n  indexFiles              index.php, index.html\n}\n", ctrHome, v.DocRoot)
		if v.PHP != "" {
			fmt.Fprintf(&h, "\nscripthandler {\n  add                     lsapi:lsphp%s php\n}\n", v.PHP)
		} else {
			// A static site must never hand out PHP source as text.
			h.WriteString("\ncontext exp:\\.(php[0-9]?|phtml|phar)$ {\n  allowBrowse             0\n}\n")
		}
		h.WriteString("\nrewrite {\n  enable                  1\n  autoLoadHtaccess        1\n}\n")
		fmt.Fprintf(&h, "\nmodule cache {\n  storagePath             %s/%s/%s\n}\n", ctrHome, lscacheDir, v.Name)
		files["ols/vhosts/"+v.Name+".conf"] = []byte(h.String())
	}
	return files
}

// hashFiles is a stable hash of the rendered files.
func hashFiles(files map[string][]byte) string {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		fmt.Fprintf(h, "%s\x00%d\x00", k, len(files[k]))
		h.Write(files[k])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// buildSpec is the one place that decides how an account container runs.
func (s *Service) buildSpec(name string, uid, gid uint32, port uint32, lim limits, imageID, configHash string) ctrSpec {
	dir := path.Join(s.Runtime.Root, name)
	return ctrSpec{
		Name:        containerName(name),
		ImageRef:    s.Runtime.Image,
		ImageID:     imageID,
		User:        strconv.FormatUint(uint64(uid), 10) + ":" + strconv.FormatUint(uint64(gid), 10),
		Network:     networkName(name),
		HostPort:    port,
		MemoryBytes: int64(lim.MemoryMB) << 20,
		NanoCPUs:    int64(lim.CPUMillis) * 1_000_000,
		Pids:        int64(lim.Pids),
		Binds: append([]bindMount{
			{Source: s.home(name), Target: ctrHome},
			{Source: path.Join(dir, "ols"), Target: ctrConfigDir, ReadOnly: true},
			{Source: path.Join(dir, "cron"), Target: ctrCronDir, ReadOnly: true},
			{Source: path.Join(dir, "passwd"), Target: "/etc/passwd", ReadOnly: true},
			{Source: path.Join(dir, "group"), Target: "/etc/group", ReadOnly: true},
		}, s.mariadbMount()...),
		Tmpfs: map[string]string{
			"/tmp": "rw,nosuid,nodev,size=256m,mode=1777",
			// OpenLiteSpeed insists this is a real directory it owns.
			"/usr/local/lsws/extapp-sock": fmt.Sprintf("rw,nosuid,nodev,noexec,size=1m,mode=0711,uid=%d,gid=%d", uid, gid),
		},
		ReadOnly:    true,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		ConfigHash:  configHash,
	}
}

// mariadbMount gives the container MariaDB's socket directory, read-only,
// at /run/mysqld: PHP's default socket path. Users log in with their own
// passwords; root's unix_socket login needs uid 0, which containers never
// have.
func (s *Service) mariadbMount() []bindMount {
	if s.Databases.Socket == "" {
		return nil
	}
	return []bindMount{{Source: path.Dir(s.Databases.Socket), Target: "/run/mysqld", ReadOnly: true}}
}

// EnsureAccountRuntime writes the account's server config and makes its
// container match the request.
func (s *Service) EnsureAccountRuntime(ctx context.Context, req *agentv1.EnsureAccountRuntimeRequest) (*agentv1.EnsureAccountRuntimeResponse, error) {
	name, uid, err := s.checkRef(req.GetAccount())
	if err != nil {
		return nil, err
	}
	if s.docker == nil || s.Runtime.Image == "" {
		return nil, errRuntimeUnavailable
	}
	if !s.host.isRoot() {
		return nil, errNotRoot
	}
	port := req.GetHostPort()
	if port < 1024 || port > 65535 {
		return nil, errInvalidRuntime
	}
	vhosts, err := s.checkVhosts(req.GetVhosts())
	if err != nil {
		return nil, err
	}
	idx, err := s.passwd()
	if err != nil {
		return nil, err
	}
	e, ok := idx.byName[LinuxUserPrefix+name]
	if !ok {
		return nil, errMissing
	}
	if e.UID != uid {
		return nil, errConflict
	}
	lim := resolveLimits(req.GetLimits())

	// Every site needs its document root; create the missing ones as the
	// account's user before the web server is pointed at them.
	var roots []string
	for _, v := range vhosts {
		if !slices.Contains(roots, v.DocRoot) {
			roots = append(roots, v.DocRoot)
		}
	}
	if len(roots) > 0 {
		if err := s.host.ensureDocRoots(s.Accounts.Root, name, e.UID, e.GID, roots); err != nil {
			if errors.Is(err, errDocRootBlocked) || errors.Is(err, errRootUnsafe) {
				return nil, err
			}
			return nil, status.Error(codes.Internal, "create document roots")
		}
	}

	files := renderRuntimeFiles(e.UID, e.GID, vhosts, lim)
	if err := s.host.writeRuntime(s.Runtime.Root, name, e.GID, files); err != nil {
		if errors.Is(err, errRootUnsafe) {
			return nil, errRootUnsafe
		}
		return nil, status.Error(codes.Internal, "write runtime config")
	}
	// The cron directory is mounted too; its crontab is only ever replaced
	// by WriteCrontab, never reset here.
	if err := s.host.ensureCron(s.Runtime.Root, name, e.GID, []byte(cronHeader)); err != nil {
		if errors.Is(err, errRootUnsafe) {
			return nil, errRootUnsafe
		}
		return nil, status.Error(codes.Internal, "write cron config")
	}

	imageID, err := s.docker.imageID(ctx, s.Runtime.Image)
	if err != nil {
		return nil, dockerFailure(err, "inspect image")
	}
	labels := map[string]string{labelAccount: name}
	if err := s.docker.ensureNetwork(ctx, networkName(name), labels); err != nil {
		return nil, dockerFailure(err, "ensure network")
	}
	spec := s.buildSpec(name, e.UID, e.GID, port, lim, imageID, hashFiles(files))
	h := spec.hash()
	spec.Labels = map[string]string{labelAccount: name, labelSpec: h, labelImage: s.Runtime.Image}

	cur, err := s.docker.inspect(ctx, spec.Name)
	if err != nil {
		return nil, dockerFailure(err, "inspect container")
	}
	recreated := false
	if !cur.Exists || cur.Labels[labelSpec] != h {
		if cur.Exists {
			if _, err := s.docker.remove(ctx, spec.Name); err != nil {
				return nil, dockerFailure(err, "remove old container")
			}
		}
		if err := s.docker.create(ctx, spec); err != nil {
			return nil, dockerFailure(err, "create container")
		}
		recreated = true
		cur = ctrState{Exists: true, State: "created"}
	}
	switch {
	case req.GetSuspended() && cur.State == "running":
		if err := s.docker.stop(ctx, spec.Name); err != nil {
			return nil, dockerFailure(err, "stop container")
		}
	case !req.GetSuspended() && cur.State != "running":
		if err := s.docker.start(ctx, spec.Name); err != nil {
			return nil, dockerFailure(err, "start container")
		}
	}
	// App containers follow the account: stopped while it is suspended.
	if s.Runtime.appsConfigured() {
		if err := s.setAppsRunning(ctx, name, !req.GetSuspended()); err != nil {
			return nil, err
		}
	}
	after, err := s.docker.inspect(ctx, spec.Name)
	if err != nil {
		return nil, dockerFailure(err, "inspect container")
	}
	return &agentv1.EnsureAccountRuntimeResponse{Recreated: recreated, State: after.State, Image: s.Runtime.Image}, nil
}

// RemoveAccountRuntime removes the container, network and config directory.
func (s *Service) RemoveAccountRuntime(ctx context.Context, req *agentv1.RemoveAccountRuntimeRequest) (*agentv1.RemoveAccountRuntimeResponse, error) {
	name, _, err := s.checkRef(req.GetAccount())
	if err != nil {
		return nil, err
	}
	if s.docker == nil {
		return nil, errRuntimeUnavailable
	}
	if !s.host.isRoot() {
		return nil, errNotRoot
	}
	c, err := s.docker.remove(ctx, containerName(name))
	if err != nil {
		return nil, dockerFailure(err, "remove container")
	}
	// App and build containers use the account's network: they go first.
	ac, err := s.removeAccountApps(ctx, name)
	if err != nil {
		return nil, err
	}
	c = c || ac
	n, err := s.docker.removeNetwork(ctx, networkName(name))
	if err != nil {
		return nil, dockerFailure(err, "remove network")
	}
	d, err := s.host.removeRuntime(s.Runtime.Root, name)
	if err != nil {
		return nil, status.Error(codes.Internal, "remove runtime config")
	}
	return &agentv1.RemoveAccountRuntimeResponse{Removed: c || n || d}, nil
}

// dockerFailure keeps the agent's own status errors and hides Docker's
// messages (they can contain host paths) behind a fixed one.
func dockerFailure(err error, what string) error {
	if _, ok := status.FromError(err); ok {
		return err
	}
	return status.Error(codes.Internal, what+" failed")
}
