//go:build linux

package commands

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// realDBService runs the database commands against a real MariaDB, as root
// (unix_socket login). It needs ORBIO_TEST_MARIADB_SOCKET, e.g.
// /srv/orbiopanel-dev/mariadb/mysqld.sock (make dev-up). The accounts exist
// only in a test passwd file; no Linux users are created.
func realDBService(t *testing.T) (*Service, string) {
	t.Helper()
	socket := os.Getenv("ORBIO_TEST_MARIADB_SOCKET")
	if socket == "" {
		t.Skip("set ORBIO_TEST_MARIADB_SOCKET to run against MariaDB")
	}
	needRoot(t)
	m, err := NewMariaDB(socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	etc := t.TempDir()
	passwd := "h_zdbshop:x:20031:20031::/x:/usr/sbin/nologin\nh_zdbshopxa:x:20032:20032::/x:/usr/sbin/nologin\n"
	if err := os.WriteFile(filepath.Join(etc, "passwd"), []byte(passwd), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Service{EtcRoot: etc, Accounts: AccountConfig{Root: "/nonexistent", UIDMin: 20000, UIDMax: 29999}, host: linuxHost{}}
	s.UseDatabases(DatabasesConfig{Socket: socket}, m)
	purge := func() {
		for _, a := range []*agentv1.AccountRef{ref("zdbshop", 20031), ref("zdbshopxa", 20032)} {
			_, _ = s.PurgeDatabases(context.Background(), &agentv1.PurgeDatabasesRequest{Meta: meta(), Account: a})
		}
	}
	purge()
	t.Cleanup(purge)
	return s, socket
}

// asUser opens a connection as a customer database user, as PHP would.
func asUser(t *testing.T, socket, user, password string) *sql.DB {
	t.Helper()
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr = user, password, "unix", socket
	cfg.Timeout = 5 * time.Second
	conn, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(conn)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestLinuxDatabasesAgainstMariaDB(t *testing.T) {
	s, socket := realDBService(t)
	ctx := context.Background()
	shop, other := ref("zdbshop", 20031), ref("zdbshopxa", 20032)

	_, err := s.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: meta(), Account: shop, Name: "a_b"})
	must(t, err)
	// The neighbour's database that an unescaped grant on zdbshop_a_b would also cover.
	_, err = s.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: meta(), Account: other, Name: "b"})
	must(t, err)
	u, err := s.CreateDbUser(ctx, &agentv1.CreateDbUserRequest{Meta: meta(), Account: shop, Name: "app"})
	must(t, err)
	_, err = s.SetDbAccess(ctx, &agentv1.SetDbAccessRequest{Meta: meta(), Account: shop, User: "app", Database: "a_b", Access: agentv1.DbAccess_DB_ACCESS_ALL})
	must(t, err)

	app := asUser(t, socket, "zdbshop_app", u.GetPassword())
	for _, q := range []string{
		"CREATE TABLE zdbshop_a_b.t (id INT PRIMARY KEY)",
		"INSERT INTO zdbshop_a_b.t VALUES (1)",
	} {
		if _, err := app.ExecContext(ctx, q); err != nil {
			t.Fatalf("own database: %s: %v", q, err)
		}
	}
	for _, q := range []string{
		"CREATE TABLE zdbshopxa_b.t (id INT)",
		"CREATE DATABASE zdbshop_new",
		"SELECT * FROM mysql.user",
	} {
		if _, err := app.ExecContext(ctx, q); err == nil {
			t.Errorf("allowed: %s", q)
		}
	}
	var visible int
	must(t, app.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name LIKE 'zdb%'").Scan(&visible))
	if visible != 1 {
		t.Errorf("user sees %d of the zdb databases, want only its own", visible)
	}
	var maxConn int
	must(t, s.db.(*MariaDB).db.QueryRowContext(ctx, "SELECT max_user_connections FROM mysql.user WHERE user = 'zdbshop_app'").Scan(&maxConn))
	if maxConn != maxUserConnections {
		t.Errorf("max_user_connections = %d", maxConn)
	}

	// Read only: reads work, writes do not.
	_, err = s.SetDbAccess(ctx, &agentv1.SetDbAccessRequest{Meta: meta(), Account: shop, User: "app", Database: "a_b", Access: agentv1.DbAccess_DB_ACCESS_READ_ONLY})
	must(t, err)
	ro := asUser(t, socket, "zdbshop_app", u.GetPassword())
	var n int
	if err := ro.QueryRowContext(ctx, "SELECT COUNT(*) FROM zdbshop_a_b.t").Scan(&n); err != nil || n != 1 {
		t.Fatalf("read-only select: %d %v", n, err)
	}
	if _, err := ro.ExecContext(ctx, "INSERT INTO zdbshop_a_b.t VALUES (2)"); err == nil {
		t.Error("read-only user wrote")
	}

	// A new password replaces the old one.
	r, err := s.ResetDbUserPassword(ctx, &agentv1.ResetDbUserPasswordRequest{Meta: meta(), Account: shop, Name: "app"})
	must(t, err)
	if err := asUser(t, socket, "zdbshop_app", u.GetPassword()).PingContext(ctx); err == nil {
		t.Error("old password still works")
	}
	if err := asUser(t, socket, "zdbshop_app", r.GetPassword()).PingContext(ctx); err != nil {
		t.Errorf("new password: %v", err)
	}

	list, err := s.ListDatabases(ctx, &agentv1.ListDatabasesRequest{Meta: meta(), Account: shop})
	must(t, err)
	if len(list.GetDatabases()) != 1 || list.GetDatabases()[0].GetName() != "a_b" || list.GetDatabases()[0].GetSizeBytes() == 0 ||
		len(list.GetUsers()) != 1 || list.GetUsers()[0] != "app" {
		t.Fatalf("list = %v", list)
	}

	// Dropping a database removes the grants on it: one created later under
	// the same name starts with no access.
	_, err = s.DropDatabase(ctx, &agentv1.DropDatabaseRequest{Meta: meta(), Account: shop, Name: "a_b"})
	must(t, err)
	_, err = s.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: meta(), Account: shop, Name: "a_b"})
	must(t, err)
	if _, err := asUser(t, socket, "zdbshop_app", r.GetPassword()).ExecContext(ctx, "CREATE TABLE zdbshop_a_b.t2 (id INT)"); err == nil {
		t.Error("access survived dropping the database")
	}

	// Purge leaves the other account alone.
	p, err := s.PurgeDatabases(ctx, &agentv1.PurgeDatabasesRequest{Meta: meta(), Account: shop})
	must(t, err)
	if p.GetDatabasesDropped() != 1 || p.GetUsersDropped() != 1 {
		t.Fatalf("purge = %v", p)
	}
	ol, err := s.ListDatabases(ctx, &agentv1.ListDatabasesRequest{Meta: meta(), Account: other})
	must(t, err)
	if len(ol.GetDatabases()) != 1 {
		t.Fatalf("other account after purge: %v", ol)
	}
}
