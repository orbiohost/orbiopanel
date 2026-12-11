// Command orbiopanel-agent is the only Orbiopanel process that runs as root.
// It serves a fixed, typed gRPC API (packages/proto) on a Unix socket and
// accepts connections only from the panel API's Linux user (SO_PEERCRED).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/commands"
	"github.com/orbiopanel/orbiopanel/apps/agent/internal/server"
	"github.com/orbiopanel/orbiopanel/apps/agent/internal/version"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "orbiopanel-agent:", err)
		os.Exit(1)
	}
}

func run() error {
	socket := flag.String("socket", "/run/orbiopanel/agent.sock", "Unix socket path")
	apiUser := flag.String("api-user", "orbio-api", "Linux user allowed to connect")
	group := flag.String("socket-group", "orbio-agent", "group that owns the socket")
	accountsRoot := flag.String("accounts-root", commands.DefaultAccounts.Root, "directory that holds hosting account homes")
	uidMin := flag.Uint("account-uid-min", uint(commands.DefaultAccounts.UIDMin), "lowest uid for hosting accounts")
	uidMax := flag.Uint("account-uid-max", uint(commands.DefaultAccounts.UIDMax), "highest uid for hosting accounts")
	runtimeRoot := flag.String("runtime-root", commands.DefaultRuntimeRoot, "directory that holds each account's web server config")
	olsImage := flag.String("ols-image", "", "site runtime image (pin by digest in production); empty turns account containers off")
	phpVersions := flag.String("php-versions", "8.3,8.4,8.5,8.6", "PHP versions the site image offers (its PHP_VERSIONS build argument)")
	nodeImage := flag.String("node-image", "", "Node.js app image reference (pin by digest in production); empty turns apps off")
	nodeVersions := flag.String("node-versions", "22,24,26", "Node.js major versions the app image offers (its node-versions label)")
	pythonImage := flag.String("python-image", "", "Python app image reference (pin by digest in production); empty turns Python apps off")
	pythonVersions := flag.String("python-versions", "3.11,3.12,3.13,3.14,3.15", "Python versions the Python app image offers (its python-versions label)")
	rubyImage := flag.String("ruby-image", "", "Ruby app image reference (pin by digest in production); empty turns Ruby apps off")
	rubyVersions := flag.String("ruby-versions", "3.3,3.4,4.0", "Ruby versions the Ruby app image offers (its ruby-versions label)")
	dockerHost := flag.String("docker-host", commands.DefaultDockerHost, "Docker Engine socket")
	edgeDir := flag.String("edge-dir", "", "directory for Caddy's config and uploaded certificates (e.g. /etc/caddy/orbiopanel); empty turns the edge off")
	caddySocket := flag.String("caddy-admin-socket", "/run/caddy/admin.sock", "Caddy's admin API Unix socket")
	caddyGroup := flag.String("caddy-group", "caddy", "group Caddy runs as (may read the edge directory)")
	edgeHTTP := flag.String("edge-http-addr", ":80", "Caddy's HTTP listen address")
	edgeHTTPS := flag.String("edge-https-addr", ":443", "Caddy's HTTPS listen address")
	mailHost := flag.String("mail-host", "", "the mail server's public name, for which Caddy keeps a certificate (empty: none)")
	webmail := flag.String("webmail", "", "the webmail's address, e.g. 127.0.0.1:8083, which Caddy serves at --mail-host (empty: none)")
	webmailContainer := flag.String("webmail-container", "orbiopanel-webmail-1", "the webmail's container, in which the data of deleted mailboxes is removed")
	panelHost := flag.String("panel-host", "", "the panel's own host name, served by Caddy (empty: none, as in development)")
	panelAPI := flag.String("panel-api-upstream", "127.0.0.1:8081", "the panel API's address")
	panelWeb := flag.String("panel-web-upstream", "127.0.0.1:3000", "the panel web app's address")
	acmeEmail := flag.String("acme-email", "", "contact address for ACME accounts")
	acmeCA := flag.String("acme-ca", "", "ACME directory URL replacing Let's Encrypt and ZeroSSL (e.g. Pebble in development)")
	acmeCARoot := flag.String("acme-ca-root", "", "PEM file Caddy trusts for --acme-ca's HTTPS")
	edgeLogDir := flag.String("edge-log-dir", "", "directory for the panel's access log (e.g. /var/log/caddy)")
	backupImage := flag.String("backup-image", "", "restic image for backups (pin by digest in production); empty turns backups off")
	backupAllowHTTP := flag.Bool("backup-allow-http", false, "let an S3 backup destination use plain HTTP (development only)")
	malwareImage := flag.String("malware-image", "", "ClamAV image for malware scans (pin by digest in production); empty turns scans off")
	malwareDB := flag.String("malware-db", "", "host folder freshclam keeps signatures in, mounted over the image's own; empty uses the image's")
	firewall := flag.String("firewall", "", `nftables firewall: "host" manages the host's table "inet orbiopanel"; "container:<name>" uses that container's network namespace (development); empty turns it off`)
	crowdsec := flag.String("crowdsec", "", `CrowdSec decisions through cscli: "host" runs /usr/bin/cscli; "container:<name>" runs it in that container (development); empty turns it off`)
	mailMode := flag.String("mail", "", `mail server set up by deploy/mail/setup.sh: "host" uses the host's Postfix, Dovecot and Rspamd; "container:<name>" runs their tools in that container (development); empty turns mail off`)
	mailDir := flag.String("mail-dir", "/etc/orbiopanel/mail", "directory for the lists the mail server reads")
	mailRoot := flag.String("mail-root", "/var/vmail", "directory that holds the mail")
	mailGID := flag.Uint("mail-gid", 5001, "gid of the group orbio-mail, which may read --mail-dir")
	diskQuota := flag.String("disk-quota", "", `disk limits: "host" sets user quotas on the file system of --accounts-root, if it has them; empty only measures`)
	sshPort := flag.Uint("ssh-port", 22, "SSH port the firewall always keeps open")
	backupRoot := flag.String("backup-root", "/var/lib/orbiopanel/backups", "directory that holds each account's backup repository")
	mariadbSocket := flag.String("mariadb-socket", "", "MariaDB's Unix socket for customer databases (e.g. /run/mysqld/mysqld.sock); empty turns databases off")
	maxUploadMB := flag.Uint("max-upload-mb", commands.DefaultMaxUpload>>20, "largest file the file manager accepts as one upload, in MiB")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version.Version)
		return nil
	}

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	u, err := user.Lookup(*apiUser)
	if err != nil {
		return fmt.Errorf("lookup api user %q: %w", *apiUser, err)
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return err
	}
	if uid == 0 {
		return errors.New("refusing to allow uid 0 as the API user")
	}
	g, err := user.LookupGroup(*group)
	if err != nil {
		return fmt.Errorf("lookup socket group %q: %w", *group, err)
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return err
	}

	accounts := commands.AccountConfig{Root: filepath.Clean(*accountsRoot), UIDMin: uint32(*uidMin), UIDMax: uint32(*uidMax)} //nolint:gosec // range checked below
	if !filepath.IsAbs(accounts.Root) || accounts.Root == "/" {
		return fmt.Errorf("accounts root %q must be an absolute directory below /", *accountsRoot)
	}
	if *uidMin < 1000 || *uidMax > 1<<31 || *uidMin > *uidMax {
		return errors.New("account uid range must be within 1000..2^31 and min <= max")
	}

	rt := commands.RuntimeConfig{Root: filepath.Clean(*runtimeRoot), Image: *olsImage}
	if !filepath.IsAbs(rt.Root) || rt.Root == "/" || rt.Root == accounts.Root {
		return fmt.Errorf("runtime root %q must be an absolute directory below / and not the accounts root", *runtimeRoot)
	}
	if rt.PHPVersions, err = commands.ParsePHPVersions(*phpVersions); err != nil {
		return err
	}
	rt.NodeImage = *nodeImage
	if rt.NodeVersions, err = commands.ParseNodeVersions(*nodeVersions); err != nil {
		return err
	}
	rt.PythonImage = *pythonImage
	if rt.PythonVersions, err = commands.ParsePythonVersions(*pythonVersions); err != nil {
		return err
	}
	rt.RubyImage = *rubyImage
	if rt.RubyVersions, err = commands.ParseRubyVersions(*rubyVersions); err != nil {
		return err
	}
	var docker *commands.Docker
	if rt.Image != "" {
		if docker, err = commands.NewDocker(*dockerHost); err != nil {
			return fmt.Errorf("docker client: %w", err)
		}
		defer docker.Close()
	} else {
		log.Warn("agent.runtime_off", "reason", "no --ols-image; account containers are disabled")
	}

	edge := commands.EdgeConfig{
		Dir: *edgeDir, AdminSocket: *caddySocket, HTTPAddr: *edgeHTTP, HTTPSAddr: *edgeHTTPS,
		PanelHost: *panelHost, PanelAPI: *panelAPI, PanelWeb: *panelWeb, MailHost: *mailHost, Webmail: *webmail,
		ACMEEmail: *acmeEmail, ACMECA: *acmeCA, ACMECARoot: *acmeCARoot, LogDir: *edgeLogDir,
	}
	if edge.Dir != "" {
		edge.Dir = filepath.Clean(edge.Dir)
		cg, err := user.LookupGroup(*caddyGroup)
		if err != nil {
			return fmt.Errorf("lookup caddy group %q: %w", *caddyGroup, err)
		}
		cgid, err := strconv.ParseUint(cg.Gid, 10, 32)
		if err != nil {
			return err
		}
		edge.GID = uint32(cgid)
	}
	if err := edge.Validate(); err != nil {
		return err
	}
	slog.SetDefault(log)
	svc := commands.New(accounts, rt, edge, commands.FilesConfig{MaxUploadBytes: uint64(*maxUploadMB) << 20}, docker)
	if *backupImage != "" {
		root := filepath.Clean(*backupRoot)
		if !filepath.IsAbs(root) || root == "/" || root == accounts.Root || root == rt.Root {
			return fmt.Errorf("backup root %q must be an absolute directory of its own", *backupRoot)
		}
		svc.Backups = commands.BackupConfig{Image: *backupImage, Root: root, AllowHTTP: *backupAllowHTTP}
	} else {
		log.Warn("agent.backups_off", "reason", "no --backup-image")
	}
	if *malwareImage != "" {
		if *malwareDB != "" && !filepath.IsAbs(*malwareDB) {
			return fmt.Errorf("--malware-db %q must be an absolute path", *malwareDB)
		}
		svc.Malware = commands.MalwareConfig{Image: *malwareImage, DBDir: *malwareDB}
	}
	if *sshPort == 0 || *sshPort > 65535 {
		return fmt.Errorf("--ssh-port %d is not a port", *sshPort)
	}
	switch {
	case *firewall == "host":
		// Rules applied in a private network namespace (the unit's
		// PrivateNetwork=yes) would protect nothing: refuse.
		self, err1 := os.Readlink("/proc/self/ns/net")
		host, err2 := os.Readlink("/proc/1/ns/net")
		if err1 != nil || err2 != nil || self != host {
			return errors.New("--firewall host needs the host's network namespace: install deploy/systemd/firewall/orbiopanel-firewall.conf")
		}
		svc.Firewall = commands.FirewallConfig{SSHPort: uint32(*sshPort), Nft: commands.HostNft} // #nosec G115 -- checked above
	case strings.HasPrefix(*firewall, "container:") && docker != nil:
		svc.Firewall = commands.FirewallConfig{SSHPort: uint32(*sshPort), Nft: commands.ContainerNft(docker, strings.TrimPrefix(*firewall, "container:"))} // #nosec G115 -- checked above
	case *firewall != "":
		return fmt.Errorf("--firewall %q: want host or container:<name> (with a runtime image)", *firewall)
	default:
		log.Warn("agent.firewall_off", "reason", "no --firewall")
	}
	switch {
	case *crowdsec == "host":
		// cscli talks to CrowdSec's local API over TCP on the host.
		self, err1 := os.Readlink("/proc/self/ns/net")
		host, err2 := os.Readlink("/proc/1/ns/net")
		if err1 != nil || err2 != nil || self != host {
			return errors.New("--crowdsec host needs the host's network namespace: install deploy/systemd/crowdsec/orbiopanel-crowdsec.conf")
		}
		svc.CrowdSec = commands.CrowdSecConfig{Cscli: commands.HostCscli}
	case strings.HasPrefix(*crowdsec, "container:") && docker != nil:
		svc.CrowdSec = commands.CrowdSecConfig{Cscli: commands.ContainerCscli(docker, strings.TrimPrefix(*crowdsec, "container:"))}
	case *crowdsec != "":
		return fmt.Errorf("--crowdsec %q: want host or container:<name> (with a runtime image)", *crowdsec)
	}
	if *mailMode != "" {
		if *mailGID == 0 || *mailGID > 1<<31-1 {
			return errors.New("--mail-gid must be a group other than root's")
		}
		svc.Mail = commands.MailConfig{Dir: filepath.Clean(*mailDir), Root: filepath.Clean(*mailRoot), GID: int(*mailGID)} // #nosec G115 -- checked above
		for _, d := range []string{svc.Mail.Dir, svc.Mail.Root} {
			if !filepath.IsAbs(d) || d == "/" || d == accounts.Root || d == rt.Root {
				return fmt.Errorf("mail directory %q must be an absolute directory of its own", d)
			}
		}
	}
	switch *diskQuota {
	case "":
	case "host":
		svc.DiskQuota = true
	default:
		return fmt.Errorf("--disk-quota %q: want host", *diskQuota)
	}
	switch {
	case *mailMode == "host":
		svc.Mail.Run = commands.HostMail
	case strings.HasPrefix(*mailMode, "container:") && docker != nil:
		svc.Mail.Run = commands.ContainerMail(docker, strings.TrimPrefix(*mailMode, "container:"))
	case *mailMode != "":
		return fmt.Errorf("--mail %q: want host or container:<name> (with a runtime image)", *mailMode)
	}
	if *webmail != "" {
		if docker == nil {
			return errors.New("--webmail needs a runtime image")
		}
		svc.Mail.Forget = commands.WebmailForget(docker, *webmailContainer)
	}
	if *mariadbSocket == "" {
		log.Warn("agent.databases_off", "reason", "no --mariadb-socket")
	} else {
		if !filepath.IsAbs(*mariadbSocket) {
			return errors.New("--mariadb-socket must be an absolute path")
		}
		mdb, err := commands.NewMariaDB(*mariadbSocket)
		if err != nil {
			return fmt.Errorf("mariadb: %w", err)
		}
		defer mdb.Close()
		svc.UseDatabases(commands.DatabasesConfig{Socket: *mariadbSocket}, mdb)
	}
	if edge.Dir == "" {
		log.Warn("agent.edge_off", "reason", "no --edge-dir; sites are not routed through Caddy")
	} else if os.Geteuid() == 0 {
		// A new server has no Caddy config yet: write one without sites so
		// Caddy can start. An existing one is left alone.
		if err := svc.BootstrapEdge(func(p string) bool { _, err := os.Lstat(p); return err == nil }); err != nil {
			return fmt.Errorf("bootstrap edge config: %w", err)
		}
	}

	l, err := server.ListenUnix(*socket, gid)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	srv := server.New(svc, server.Options{AllowedUIDs: []uint32{uint32(uid)}, Logger: log})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		log.Info("agent.shutdown")
		srv.GracefulStop()
	}()

	log.Info("agent.start", "version", version.Version, "socket", *socket, "api_uid", uid,
		"accounts_root", accounts.Root, "runtime_root", rt.Root, "ols_image", rt.Image, "edge_dir", edge.Dir,
		"root", os.Geteuid() == 0)
	return srv.Serve(l)
}
