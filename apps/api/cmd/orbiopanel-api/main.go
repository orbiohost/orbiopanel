// Command orbiopanel-api is the panel API server and background worker.
//
//	orbiopanel-api serve             HTTP API (runs as the unprivileged orbio-api user)
//	orbiopanel-api worker            background jobs (Asynq)
//	orbiopanel-api migrate up|down|status
//	orbiopanel-api admin create --email E --name N   (password read from the terminal or stdin)
//	orbiopanel-api openapi           print the OpenAPI 3.1 document
//	orbiopanel-api audit verify      verify the audit log hash chain
//	orbiopanel-api keygen [--version N]   print a new master-key line
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"golang.org/x/term"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/auth"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/config"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/crypto"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/httpapi"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/mail"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/pdns"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "orbiopanel-api:", err)
		os.Exit(1)
	}
}

func usage() error {
	return errors.New("usage: orbiopanel-api serve|worker|migrate|admin create|openapi|audit verify|keygen")
}

func run(args []string) error {
	if len(args) == 0 {
		return usage()
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	switch args[0] {
	case "keygen":
		fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
		v := fs.Uint("version", 1, "key version")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		line, err := crypto.GenerateKeyLine(uint32(*v)) //nolint:gosec // small operator input
		if err != nil {
			return err
		}
		fmt.Println(line)
		return nil
	case "openapi":
		return printOpenAPI()
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg.DevMode)

	switch args[0] {
	case "migrate":
		if len(args) < 2 {
			return errors.New("usage: migrate up|down|status")
		}
		if cfg.MigrateURL == "" {
			return errors.New("ORBIO_MIGRATE_DATABASE_URL is required")
		}
		return db.Migrate(ctx, cfg.MigrateURL, args[1])
	case "serve":
		return serve(ctx, cfg, log)
	case "worker":
		return worker(ctx, cfg, log)
	case "admin":
		if len(args) < 2 || args[1] != "create" {
			return errors.New("usage: admin create --email E --name N")
		}
		return adminCreate(ctx, cfg, log, args[2:])
	case "audit":
		if len(args) < 2 || args[1] != "verify" {
			return errors.New("usage: audit verify")
		}
		return auditVerify(ctx, cfg)
	}
	return usage()
}

func newLogger(dev bool) *slog.Logger {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo, ReplaceAttr: audit.SlogReplaceAttr}
	if dev {
		return slog.New(slog.NewTextHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, opts))
}

func redisClient(ctx context.Context, url string) (*redis.Client, asynq.RedisConnOpt, error) {
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, nil, fmt.Errorf("redis url: %w", err)
	}
	rdb := redis.NewClient(opt)
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := rdb.Ping(pctx).Err(); err != nil {
		return nil, nil, fmt.Errorf("redis ping: %w", err)
	}
	aopt, err := asynq.ParseRedisURI(url)
	if err != nil {
		return nil, nil, err
	}
	return rdb, aopt, nil
}

func serve(ctx context.Context, cfg *config.Config, log *slog.Logger) error {
	if err := cfg.RequireRuntime(); err != nil {
		return err
	}
	keys, err := crypto.LoadKeyringFile(cfg.MasterKeyFile)
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	rdb, aopt, err := redisClient(ctx, cfg.RedisURL)
	if err != nil {
		return err
	}
	defer rdb.Close()
	agent, err := agentclient.Dial(cfg.AgentSocket)
	if err != nil {
		return err
	}
	defer agent.Close()
	aclient := asynq.NewClient(aopt)
	defer aclient.Close()

	q := sqlc.New(pool)
	dns, err := dnsClient(cfg)
	if err != nil {
		return err
	}
	_, handler, err := httpapi.New(httpapi.Deps{
		Cfg: cfg, Pool: pool, Q: q, Redis: rdb,
		Sessions: auth.NewSessionStore(q, rdb, cfg.SessionIdle, cfg.SessionAbsolute),
		Hasher:   auth.NewHasher(cfg.ArgonParallel),
		Keys:     keys,
		Limiter:  ratelimit.New(rdb),
		Audit:    audit.New(pool, log),
		Agent:    agent,
		Jobs:     jobs.NewClient(q, aclient),
		DNS:      dns,
		Log:      log,
	})
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    32 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("api.start", "addr", cfg.ListenAddr, "origin", cfg.Origin())
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shut, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return srv.Shutdown(shut)
}

func worker(ctx context.Context, cfg *config.Config, log *slog.Logger) error {
	if err := cfg.RequireRuntime(); err != nil {
		return err
	}
	// The worker opens uploaded certificate keys to hand them to the agent.
	keys, err := crypto.LoadKeyringFile(cfg.MasterKeyFile)
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	rdb, aopt, err := redisClient(ctx, cfg.RedisURL)
	if err != nil {
		return err
	}
	defer rdb.Close()
	agent, err := agentclient.Dial(cfg.AgentSocket)
	if err != nil {
		return err
	}
	defer agent.Close()

	dns, err := dnsClient(cfg)
	if err != nil {
		return err
	}
	jclient := asynq.NewClient(aopt)
	defer jclient.Close()
	w := &jobs.Worker{
		DNS:  dns,
		Jobs: jobs.NewClient(sqlc.New(pool), jclient),
		Pool: pool, Q: sqlc.New(pool), Redis: rdb, Agent: agent, Audit: audit.New(pool, log), Log: log,
		PublicURL: cfg.Origin(), ServerIPs: cfg.ServerIPs, Resolver: cfg.Resolver(),
		Keys: keys, EdgeTLSAddr: cfg.EdgeTLSAddr,
		Mail: &mail.SMTP{Addr: cfg.SMTPAddr, Username: cfg.SMTPUsername, Password: cfg.SMTPPassword,
			From: cfg.SMTPFrom, RequireTLS: cfg.SMTPRequireTLS},
	}
	srv := asynq.NewServer(aopt, asynq.Config{
		Concurrency: 8,
		Logger:      asynqLogger{log},
		ErrorHandler: asynq.ErrorHandlerFunc(func(_ context.Context, t *asynq.Task, err error) {
			log.Error("job.failed", "type", t.Type(), "err", err)
		}),
	})
	if err := srv.Start(w.Mux()); err != nil {
		return err
	}
	// Background checks. The task ID dedupes across workers: a check that
	// is still queued or running is not queued again.
	sched := asynq.NewScheduler(aopt, &asynq.SchedulerOpts{Logger: asynqLogger{log}})
	if _, err := sched.Register(fmt.Sprintf("@every %s", jobs.CertCheckEvery), asynq.NewTask(jobs.TypeCertCheck, nil),
		asynq.TaskID(jobs.TypeCertCheck), asynq.MaxRetry(0), asynq.Timeout(5*time.Minute), asynq.Retention(time.Minute)); err != nil {
		srv.Shutdown()
		return err
	}
	// Cron runs: every minute, so no retention (a kept result would block
	// the next run's task ID).
	if _, err := sched.Register(fmt.Sprintf("@every %s", jobs.StatsCollectEvery), asynq.NewTask(jobs.TypeStatsCollect, nil),
		asynq.TaskID(jobs.TypeStatsCollect), asynq.MaxRetry(0), asynq.Timeout(50*time.Second)); err != nil {
		srv.Shutdown()
		return err
	}
	if _, err := sched.Register(fmt.Sprintf("@every %s", jobs.StatsHourlyEvery), asynq.NewTask(jobs.TypeStatsHourly, nil),
		asynq.TaskID(jobs.TypeStatsHourly), asynq.MaxRetry(0), asynq.Timeout(55*time.Minute)); err != nil {
		srv.Shutdown()
		return err
	}
	if _, err := sched.Register(fmt.Sprintf("@every %s", jobs.CronCollectEvery), asynq.NewTask(jobs.TypeCronCollect, nil),
		asynq.TaskID(jobs.TypeCronCollect), asynq.MaxRetry(0), asynq.Timeout(5*time.Minute)); err != nil {
		srv.Shutdown()
		return err
	}
	if _, err := sched.Register(fmt.Sprintf("@every %s", jobs.BackupScheduleEvery), asynq.NewTask(jobs.TypeBackupSchedule, nil),
		asynq.TaskID(jobs.TypeBackupSchedule), asynq.MaxRetry(0), asynq.Timeout(2*time.Minute)); err != nil {
		srv.Shutdown()
		return err
	}
	if _, err := sched.Register(fmt.Sprintf("@every %s", jobs.MalwareScheduleEvery), asynq.NewTask(jobs.TypeMalwareSchedule, nil),
		asynq.TaskID(jobs.TypeMalwareSchedule), asynq.MaxRetry(0), asynq.Timeout(2*time.Minute)); err != nil {
		srv.Shutdown()
		return err
	}
	if _, err := sched.Register(fmt.Sprintf("@every %s", jobs.FirewallSyncEvery), asynq.NewTask(jobs.TypeFirewallSync, nil),
		asynq.TaskID(jobs.TypeFirewallSync), asynq.MaxRetry(0), asynq.Timeout(time.Minute)); err != nil {
		srv.Shutdown()
		return err
	}
	if cfg.MailHostname != "" {
		if _, err := sched.Register(fmt.Sprintf("@every %s", jobs.MailSyncEvery), asynq.NewTask(jobs.TypeMailSync, nil),
			asynq.TaskID(jobs.TypeMailSync), asynq.MaxRetry(0), asynq.Timeout(3*time.Minute)); err != nil {
			srv.Shutdown()
			return err
		}
	}
	if err := sched.Start(); err != nil {
		srv.Shutdown()
		return err
	}
	log.Info("worker.start")
	<-ctx.Done()
	sched.Shutdown()
	srv.Shutdown()
	return nil
}

type asynqLogger struct{ l *slog.Logger }

func (a asynqLogger) Debug(args ...any) {}
func (a asynqLogger) Info(args ...any)  { a.l.Info(fmt.Sprint(args...)) }
func (a asynqLogger) Warn(args ...any)  { a.l.Warn(fmt.Sprint(args...)) }
func (a asynqLogger) Error(args ...any) { a.l.Error(fmt.Sprint(args...)) }
func (a asynqLogger) Fatal(args ...any) { a.l.Error(fmt.Sprint(args...)); os.Exit(1) }

func readPassword(prompt string) (string, error) {
	fd := int(os.Stdin.Fd()) //nolint:gosec // fd fits in int
	if term.IsTerminal(fd) {
		fmt.Fprint(os.Stderr, prompt)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(b), err
	}
	line, err := bufio.NewReader(io.LimitReader(os.Stdin, 1024)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func adminCreate(ctx context.Context, cfg *config.Config, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("admin create", flag.ContinueOnError)
	email := fs.String("email", "", "admin email")
	name := fs.String("name", "Administrator", "display name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	e, err := validate.Email(*email)
	if err != nil {
		return errors.New("a valid --email is required")
	}
	n, err := validate.DisplayName(*name)
	if err != nil {
		return errors.New("invalid --name")
	}
	pw, err := readPassword("Password: ")
	if err != nil {
		return err
	}
	if term.IsTerminal(int(os.Stdin.Fd())) { //nolint:gosec
		again, err := readPassword("Repeat password: ")
		if err != nil {
			return err
		}
		if again != pw {
			return errors.New("passwords do not match")
		}
	}
	if err := auth.CheckPasswordPolicy(pw, e); err != nil {
		return fmt.Errorf("password rejected: %s", strings.ReplaceAll(err.Error(), "_", " "))
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	q := sqlc.New(pool)
	if _, err := q.GetUserByEmail(ctx, e); err == nil {
		return errors.New("a user with that email already exists")
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	h, err := auth.NewHasher(1).Hash(ctx, pw)
	if err != nil {
		return err
	}
	u, err := q.CreateUser(ctx, sqlc.CreateUserParams{Email: e, Name: n, Role: authz.RoleAdmin, PasswordHash: &h})
	if err != nil {
		return err
	}
	_ = audit.New(pool, log).Write(ctx, audit.Entry{Action: "user.create", TargetType: "user", TargetID: u.ID.String(), Metadata: map[string]any{"via": "cli", "role": authz.RoleAdmin}})
	fmt.Fprintf(os.Stderr, "Created admin %s (%s)\n", e, u.ID)
	return nil
}

func auditVerify(ctx context.Context, cfg *config.Config) error {
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	n, broken, err := audit.Verify(ctx, sqlc.New(pool))
	if err != nil {
		return err
	}
	if broken != 0 {
		return fmt.Errorf("audit chain BROKEN at entry %d (after %d good entries)", broken, n)
	}
	fmt.Printf("audit chain OK: %d entries\n", n)
	return nil
}

func printOpenAPI() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	s, _, err := httpapi.New(httpapi.Deps{Cfg: cfg, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.OpenAPI(), "", "  ")
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(append(b, '\n'))
	return err
}

// dnsClient is PowerDNS's API client, or nil when DNS hosting is off.
func dnsClient(cfg *config.Config) (*pdns.Client, error) {
	if cfg.PDNSURL == "" {
		return nil, nil
	}
	return pdns.New(cfg.PDNSURL, cfg.PDNSAPIKey, cfg.DNSNameservers)
}
