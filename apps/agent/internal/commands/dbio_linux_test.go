//go:build linux

package commands

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// dbFileService has real homes ("site", uid 20010; "other", 20020) and the
// real MariaDB from ORBIO_TEST_MARIADB_SOCKET.
func dbFileService(t *testing.T) (*Service, string, string) {
	t.Helper()
	socket := os.Getenv("ORBIO_TEST_MARIADB_SOCKET")
	if socket == "" {
		t.Skip("set ORBIO_TEST_MARIADB_SOCKET to run against MariaDB")
	}
	if _, err := os.Stat("/usr/bin/mariadb-dump"); err != nil {
		t.Skip("needs the MariaDB client tools (mariadb-client)")
	}
	s, root := rootFileService(t)
	m, err := NewMariaDB(socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	s.UseDatabases(DatabasesConfig{Socket: socket}, m)
	purge := func() {
		for _, a := range []*agentv1.AccountRef{site(), ref("other", 20020)} {
			_, _ = s.PurgeDatabases(context.Background(), &agentv1.PurgeDatabasesRequest{Meta: meta(), Account: a})
		}
	}
	purge()
	t.Cleanup(purge)
	return s, root, socket
}

func TestLinuxExportImportDatabase(t *testing.T) {
	s, root, socket := dbFileService(t)
	ctx := context.Background()
	home := filepath.Join(root, "site")

	_, err := s.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: meta(), Account: site(), Name: "io"})
	must(t, err)
	u, err := s.CreateDbUser(ctx, &agentv1.CreateDbUserRequest{Meta: meta(), Account: site(), Name: "app"})
	must(t, err)
	_, err = s.SetDbAccess(ctx, &agentv1.SetDbAccessRequest{Meta: meta(), Account: site(), User: "app", Database: "io", Access: agentv1.DbAccess_DB_ACCESS_ALL})
	must(t, err)
	app := asUser(t, socket, "site_app", u.GetPassword())
	for _, q := range []string{
		"CREATE TABLE site_io.t (id int PRIMARY KEY, v text)",
		"INSERT INTO site_io.t VALUES (1, 'hello'), (2, 'DEFINER=`root`@`localhost`')",
		"CREATE TRIGGER site_io.tr BEFORE INSERT ON site_io.t FOR EACH ROW SET NEW.v = UPPER(NEW.v)",
	} {
		if _, err := app.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	// Export: a gzip file in the home, owned by the account, not readable by others.
	ex, err := s.ExportDatabase(ctx, &agentv1.ExportDatabaseRequest{Meta: meta(), Account: site(), Name: "io", Dest: "backups/databases/io.sql.gz"})
	must(t, err)
	if ex.GetInfo().GetSize() == 0 {
		t.Fatal("empty export")
	}
	fi, err := os.Stat(filepath.Join(home, "backups/databases/io.sql.gz"))
	must(t, err)
	if uid, _ := ownerOf(fi); uid != 20010 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("export owner %d mode %v", uid, fi.Mode())
	}
	f, err := os.Open(filepath.Join(home, "backups/databases/io.sql.gz"))
	must(t, err)
	zr, err := gzip.NewReader(f)
	must(t, err)
	dump, err := io.ReadAll(zr)
	must(t, err)
	_ = f.Close()
	for _, want := range []string{"CREATE TABLE `t`", "'hello'", "TRIGGER"} {
		if !strings.Contains(string(dump), want) {
			t.Errorf("dump lacks %q", want)
		}
	}
	if _, err := s.ExportDatabase(ctx, &agentv1.ExportDatabaseRequest{Meta: meta(), Account: site(), Name: "io", Dest: "backups/databases/io.sql.gz"}); !errors.Is(err, errPathExists) {
		t.Fatalf("export over an existing file: %v", err)
	}

	// Import it back after losing the table.
	if _, err := app.ExecContext(ctx, "DROP TABLE site_io.t"); err != nil {
		t.Fatal(err)
	}
	im, err := s.ImportDatabase(ctx, &agentv1.ImportDatabaseRequest{Meta: meta(), Account: site(), Name: "io", Path: "backups/databases/io.sql.gz"})
	must(t, err)
	// The DEFINER clause of the trigger was removed on the way in.
	if !im.GetOk() || im.GetBytesRead() == 0 || im.GetBytesRead() >= uint64(len(dump)) {
		t.Fatalf("import = %v", im)
	}
	var v string
	if err := app.QueryRowContext(ctx, "SELECT v FROM site_io.t WHERE id = 2").Scan(&v); err != nil || v != "DEFINER=`root`@`localhost`" {
		t.Fatalf("restored data %q %v", v, err)
	}
	// The trigger came back, defined by the import user, and still works.
	var definer string
	if err := app.QueryRowContext(ctx, "SELECT DEFINER FROM information_schema.triggers WHERE trigger_schema = 'site_io'").Scan(&definer); err != nil || definer != "site__import@localhost" {
		t.Fatalf("trigger definer %q %v", definer, err)
	}
	if _, err := app.ExecContext(ctx, "INSERT INTO site_io.t VALUES (3, 'abc')"); err != nil {
		t.Fatal(err)
	}
	if err := app.QueryRowContext(ctx, "SELECT v FROM site_io.t WHERE id = 3").Scan(&v); err != nil || v != "ABC" {
		t.Fatalf("trigger after import: %q %v", v, err)
	}
	// The import user is hidden and locked.
	list, err := s.ListDatabases(ctx, &agentv1.ListDatabasesRequest{Meta: meta(), Account: site()})
	must(t, err)
	if strings.Join(list.GetUsers(), ",") != "app" {
		t.Fatalf("users = %v", list.GetUsers())
	}
	var create string
	if err := s.db.(*MariaDB).db.QueryRowContext(ctx, "SHOW CREATE USER 'site__import'@'localhost'").Scan(&create); err != nil || !strings.Contains(create, "ACCOUNT LOCK") {
		t.Fatalf("import user not locked: %q %v", create, err)
	}
}

// A hostile .sql file reaches nothing but its own database.
func TestLinuxImportIsConfined(t *testing.T) {
	s, root, _ := dbFileService(t)
	ctx := context.Background()
	home := filepath.Join(root, "site")
	_, err := s.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: meta(), Account: site(), Name: "io"})
	must(t, err)
	_, err = s.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: meta(), Account: ref("other", 20020), Name: "x"})
	must(t, err)
	marker := filepath.Join(t.TempDir(), "pwned")
	if err := os.Chmod(filepath.Dir(marker), 0o777); err != nil {
		t.Fatal(err)
	}
	attacks := map[string]string{
		"shell":        `\! touch ` + marker + "\n",
		"system":       "system touch " + marker + "\n",
		"local infile": "CREATE TABLE f (l text);\nLOAD DATA LOCAL INFILE '/etc/shadow' INTO TABLE f;\n",
		"server file":  "SELECT 1 INTO OUTFILE '" + marker + "';\n",
		"other db":     "CREATE TABLE other_x.t (a int);\n",
		"new db":       "CREATE DATABASE site_new;\n",
		"grant":        "GRANT ALL ON *.* TO 'site__import'@'localhost';\n",
		"definer":      "CREATE DEFINER=`root`@`localhost` PROCEDURE p() SELECT 1;\nSELECT ROUTINE_NAME, DEFINER FROM information_schema.routines;\n",
		"set user":     "SET GLOBAL max_connections = 1;\n",
		"source":       "source /etc/shadow\n",
	}
	for name, sql := range attacks {
		file := "attack.sql"
		if err := os.WriteFile(filepath.Join(home, file), []byte(sql), 0o644); err != nil {
			t.Fatal(err)
		}
		must(t, os.Chown(filepath.Join(home, file), 20010, 20011))
		res, err := s.ImportDatabase(ctx, &agentv1.ImportDatabaseRequest{Meta: meta(), Account: site(), Name: "io", Path: file})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Fatalf("%s: the file ran something on the server", name)
		}
		switch name {
		case "definer":
			// Allowed, but the procedure belongs to the import user, not root.
			var definer string
			if err := s.db.(*MariaDB).db.QueryRowContext(ctx, "SELECT DEFINER FROM information_schema.routines WHERE ROUTINE_SCHEMA = 'site_io'").Scan(&definer); err != nil || definer != "site__import@localhost" {
				t.Fatalf("definer: %q %v", definer, err)
			}
		case "local infile":
			var n int
			_ = s.db.(*MariaDB).db.QueryRowContext(ctx, "SELECT COUNT(*) FROM site_io.f").Scan(&n)
			if res.GetOk() || n != 0 {
				t.Fatalf("local infile: ok=%v rows=%d", res.GetOk(), n)
			}
		default:
			if res.GetOk() || res.GetError() == "" {
				t.Fatalf("%s: import = %v", name, res)
			}
		}
		t.Logf("%s: %s", name, res.GetError())
		_ = os.Remove(filepath.Join(home, file))
	}
	if ok, _ := s.db.databaseExists(ctx, "site_new"); ok {
		t.Fatal("the import created a database")
	}
	var n int
	_ = s.db.(*MariaDB).db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'other_x'").Scan(&n)
	if n != 0 {
		t.Fatal("the import reached another account's database")
	}
	// The file is read as the account: one it may not read is refused.
	secret := filepath.Join(home, "secret.sql")
	must(t, os.WriteFile(secret, []byte("SELECT 1;\n"), 0o600))
	if _, err := s.ImportDatabase(ctx, &agentv1.ImportDatabaseRequest{Meta: meta(), Account: site(), Name: "io", Path: "secret.sql"}); !errors.Is(err, errPermission) {
		t.Fatalf("root-owned file: %v", err)
	}
	_ = unix.Unlink(secret)
}
