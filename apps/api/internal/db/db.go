// Package db opens the PostgreSQL pool and runs migrations.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/migrations"
)

// Open connects a pool and verifies connectivity.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("database url: %w", err)
	}
	cfg.MaxConns = 20
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.ConnConfig.RuntimeParams["application_name"] = "orbiopanel"
	// Bound every statement so a slow query cannot pin a connection forever.
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "15000"
	cfg.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"] = "30000"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(pctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("database ping: %w", err)
	}
	return pool, nil
}

// Migrate applies (or with down=true, rolls back one) migration using the
// schema-owner connection string.
func Migrate(ctx context.Context, url string, command string) error {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return err
	}
	sqldb := stdlib.OpenDB(*cfg.ConnConfig)
	defer func(d *sql.DB) { _ = d.Close() }(sqldb)
	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	switch command {
	case "up":
		return goose.UpContext(ctx, sqldb, ".")
	case "down":
		return goose.DownContext(ctx, sqldb, ".")
	case "status":
		return goose.StatusContext(ctx, sqldb, ".")
	default:
		return fmt.Errorf("unknown migrate command %q (up|down|status)", command)
	}
}
