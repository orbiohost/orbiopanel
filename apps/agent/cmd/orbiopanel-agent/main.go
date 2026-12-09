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
	dockerHost := flag.String("docker-host", commands.DefaultDockerHost, "Docker Engine socket")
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
	var docker *commands.Docker
	if rt.Image != "" {
		if docker, err = commands.NewDocker(*dockerHost); err != nil {
			return fmt.Errorf("docker client: %w", err)
		}
		defer docker.Close()
	} else {
		log.Warn("agent.runtime_off", "reason", "no --ols-image; account containers are disabled")
	}

	l, err := server.ListenUnix(*socket, gid)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	srv := server.New(commands.New(accounts, rt, docker), server.Options{AllowedUIDs: []uint32{uint32(uid)}, Logger: log})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		log.Info("agent.shutdown")
		srv.GracefulStop()
	}()

	log.Info("agent.start", "version", version.Version, "socket", *socket, "api_uid", uid,
		"accounts_root", accounts.Root, "runtime_root", rt.Root, "ols_image", rt.Image, "root", os.Geteuid() == 0)
	return srv.Serve(l)
}
