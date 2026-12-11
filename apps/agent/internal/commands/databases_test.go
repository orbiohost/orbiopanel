package commands

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc/codes"
)

// fakeDB is MariaDB in memory: databases, users and access by full name.
type fakeDB struct {
	dbs    map[string]uint64
	pw     map[string]string // user -> password
	access map[[2]string]agentv1.DbAccess
	calls  []string
}

func newFakeDB() *fakeDB {
	return &fakeDB{dbs: map[string]uint64{}, pw: map[string]string{}, access: map[[2]string]agentv1.DbAccess{}}
}

func (f *fakeDB) createDatabase(_ context.Context, name string) error {
	f.calls = append(f.calls, "create db "+name)
	if _, ok := f.dbs[name]; ok {
		return errDbExists
	}
	f.dbs[name] = 0
	return nil
}

func (f *fakeDB) dropDatabase(_ context.Context, name string) (bool, error) {
	f.calls = append(f.calls, "drop db "+name)
	_, ok := f.dbs[name]
	delete(f.dbs, name)
	return ok, nil
}

func (f *fakeDB) databaseExists(_ context.Context, name string) (bool, error) {
	_, ok := f.dbs[name]
	return ok, nil
}

func (f *fakeDB) createUser(_ context.Context, user, password string) error {
	f.calls = append(f.calls, "create user "+user)
	if _, ok := f.pw[user]; ok {
		return errDbUserExists
	}
	f.pw[user] = password
	return nil
}

func (f *fakeDB) setPassword(_ context.Context, user, password string) error {
	if _, ok := f.pw[user]; !ok {
		return errDbUserMissing
	}
	f.pw[user] = password
	return nil
}

func (f *fakeDB) dropUser(_ context.Context, user string) (bool, error) {
	f.calls = append(f.calls, "drop user "+user)
	_, ok := f.pw[user]
	delete(f.pw, user)
	return ok, nil
}

func (f *fakeDB) userExists(_ context.Context, user string) (bool, error) {
	_, ok := f.pw[user]
	return ok, nil
}

func (f *fakeDB) setAccess(_ context.Context, user, database string, access agentv1.DbAccess) error {
	f.calls = append(f.calls, "access "+user+" "+database+" "+access.String())
	f.access[[2]string{user, database}] = access
	return nil
}

func (f *fakeDB) databases(_ context.Context, prefix string) (map[string]uint64, error) {
	out := map[string]uint64{}
	for k, v := range f.dbs {
		if strings.HasPrefix(k, prefix) {
			out[k] = v
		}
	}
	return out, nil
}

func (f *fakeDB) users(_ context.Context, prefix string) ([]string, error) {
	var out []string
	for k := range f.pw {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (f *fakeDB) prepareImportUser(_ context.Context, user, password, database string) error {
	f.calls = append(f.calls, "import user "+user+" on "+database)
	f.pw[user] = password
	f.access[[2]string{user, database}] = agentv1.DbAccess_DB_ACCESS_ALL
	return nil
}

func (f *fakeDB) lockUser(_ context.Context, user string) error {
	f.calls = append(f.calls, "lock "+user)
	return nil
}

// newDBService has account "shop" (uid 20010) on the host and a fake MariaDB.
func newDBService(t *testing.T) (*Service, *fakeDB) {
	t.Helper()
	s, _ := newTestService(t)
	passwd := basePasswd + "h_shop:x:20010:20010::/srv/acc/shop:/usr/sbin/nologin\n"
	if err := os.WriteFile(filepath.Join(s.EtcRoot, "passwd"), []byte(passwd), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newFakeDB()
	s.db = f
	return s, f
}

func shop() *agentv1.AccountRef { return ref("shop", 20010) }

func TestDatabasesLifecycle(t *testing.T) {
	s, f := newDBService(t)
	ctx := context.Background()

	db, err := s.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: meta(), Account: shop(), Name: "wp"})
	must(t, err)
	if db.GetDatabase() != "shop_wp" {
		t.Fatalf("database = %q", db.GetDatabase())
	}
	_, err = s.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: meta(), Account: shop(), Name: "wp"})
	wantCode(t, err, codes.AlreadyExists, "db_exists")

	u, err := s.CreateDbUser(ctx, &agentv1.CreateDbUserRequest{Meta: meta(), Account: shop(), Name: "wp"})
	must(t, err)
	if u.GetUser() != "shop_wp" || !passwordRe.MatchString(u.GetPassword()) || f.pw["shop_wp"] != u.GetPassword() {
		t.Fatalf("user = %v", u)
	}
	r, err := s.ResetDbUserPassword(ctx, &agentv1.ResetDbUserPasswordRequest{Meta: meta(), Account: shop(), Name: "wp"})
	must(t, err)
	if r.GetPassword() == u.GetPassword() || f.pw["shop_wp"] != r.GetPassword() {
		t.Fatal("password not replaced")
	}

	_, err = s.SetDbAccess(ctx, &agentv1.SetDbAccessRequest{Meta: meta(), Account: shop(), User: "wp", Database: "wp", Access: agentv1.DbAccess_DB_ACCESS_ALL})
	must(t, err)
	if f.access[[2]string{"shop_wp", "shop_wp"}] != agentv1.DbAccess_DB_ACCESS_ALL {
		t.Fatal("access not set")
	}
	_, err = s.SetDbAccess(ctx, &agentv1.SetDbAccessRequest{Meta: meta(), Account: shop(), User: "nobody", Database: "wp", Access: agentv1.DbAccess_DB_ACCESS_ALL})
	wantCode(t, err, codes.NotFound, "db_user_not_found")
	_, err = s.SetDbAccess(ctx, &agentv1.SetDbAccessRequest{Meta: meta(), Account: shop(), User: "wp", Database: "none", Access: agentv1.DbAccess_DB_ACCESS_ALL})
	wantCode(t, err, codes.NotFound, "db_not_found")
	_, err = s.SetDbAccess(ctx, &agentv1.SetDbAccessRequest{Meta: meta(), Account: shop(), User: "wp", Database: "wp"})
	wantCode(t, err, codes.InvalidArgument, "invalid_db_access")

	// Another account's database is someone else's other name, never this one's.
	f.dbs["shopx_wp"] = 5
	f.pw["shopx_wp"] = "X"
	f.dbs["shop_wp"] = 1234
	list, err := s.ListDatabases(ctx, &agentv1.ListDatabasesRequest{Meta: meta(), Account: shop()})
	must(t, err)
	if len(list.GetDatabases()) != 1 || list.GetDatabases()[0].GetName() != "wp" || list.GetDatabases()[0].GetSizeBytes() != 1234 ||
		!slices.Equal(list.GetUsers(), []string{"wp"}) {
		t.Fatalf("list = %v", list)
	}

	// Dropping a database takes away every user's access first.
	f.calls = nil
	d, err := s.DropDatabase(ctx, &agentv1.DropDatabaseRequest{Meta: meta(), Account: shop(), Name: "wp"})
	must(t, err)
	if !d.GetDropped() || !slices.Equal(f.calls, []string{"access shop_wp shop_wp DB_ACCESS_NONE", "drop db shop_wp"}) {
		t.Fatalf("drop = %v, calls %v", d, f.calls)
	}

	// Purge removes only this account's databases and users.
	f.dbs["shop_a"], f.dbs["shop_b"] = 0, 0
	f.pw["shop_c"] = "x"
	p, err := s.PurgeDatabases(ctx, &agentv1.PurgeDatabasesRequest{Meta: meta(), Account: shop()})
	must(t, err)
	if p.GetDatabasesDropped() != 2 || p.GetUsersDropped() != 2 {
		t.Fatalf("purge = %v", p)
	}
	if _, ok := f.dbs["shopx_wp"]; !ok || f.pw["shopx_wp"] != "X" {
		t.Fatal("purge touched another account")
	}
}

func TestDatabasesRefuse(t *testing.T) {
	s, f := newDBService(t)
	ctx := context.Background()
	for _, name := range []string{"", "Wp", "_wp", "wp-1", "wp;drop", "a`b", "a'b", `a\b`, "a b", "é", strings.Repeat("a", 33)} {
		_, err := s.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: meta(), Account: shop(), Name: name})
		wantCode(t, err, codes.InvalidArgument, "invalid_db_name")
		_, err = s.CreateDbUser(ctx, &agentv1.CreateDbUserRequest{Meta: meta(), Account: shop(), Name: name})
		wantCode(t, err, codes.InvalidArgument, "invalid_db_name")
	}
	if len(f.calls) != 0 {
		t.Fatalf("MariaDB called with bad names: %v", f.calls)
	}
	// Account checks: unknown account, wrong uid, bad name.
	_, err := s.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: meta(), Account: ref("nobody", 20011), Name: "wp"})
	wantCode(t, err, codes.NotFound, "account_missing")
	_, err = s.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: meta(), Account: ref("shop", 20012), Name: "wp"})
	wantCode(t, err, codes.FailedPrecondition, "account_conflict")
	_, err = s.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: meta(), Account: ref("Shop", 20010), Name: "wp"})
	if err == nil {
		t.Fatal("bad account name accepted")
	}
	// Databases off.
	s.db = nil
	_, err = s.ListDatabases(ctx, &agentv1.ListDatabasesRequest{Meta: meta(), Account: shop()})
	wantCode(t, err, codes.FailedPrecondition, "databases_unavailable")
}

func TestMariaDBQuoting(t *testing.T) {
	// Grant wildcards are escaped: `shop_a_b` must not also mean shopxa_b.
	if q, err := grantDB("shop_a_b"); err != nil || q != "`shop\\_a\\_b`" {
		t.Fatalf("grantDB = %q, %v", q, err)
	}
	if q, err := ident("shop_a_b"); err != nil || q != "`shop_a_b`" {
		t.Fatalf("ident = %q, %v", q, err)
	}
	if q, err := account("shop_wp"); err != nil || q != "'shop_wp'@'localhost'" {
		t.Fatalf("account = %q, %v", q, err)
	}
	if q, err := likePrefix("shop_"); err != nil || q != "shop\\_%" {
		t.Fatalf("likePrefix = %q, %v", q, err)
	}
	for _, bad := range []string{"", "shop", "shop_", "_wp", "sh_wp", "shop_Wp", "shop_wp`", "shop_wp'", "shop_w%", "shop_w\\", "shop_wp\n", "x1234567890123456_wp"} {
		if _, err := ident(bad); err == nil {
			t.Errorf("ident(%q) accepted", bad)
		}
		if _, err := grantDB(bad); err == nil {
			t.Errorf("grantDB(%q) accepted", bad)
		}
		if _, err := account(bad); err == nil {
			t.Errorf("account(%q) accepted", bad)
		}
	}
	for _, bad := range []string{"shop", "shop%", "sh_", "shop__", "shop_x"} {
		if _, err := likePrefix(bad); err == nil {
			t.Errorf("likePrefix(%q) accepted", bad)
		}
	}
	if p := newPassword(); !passwordRe.MatchString(p) || p == newPassword() {
		t.Fatal("newPassword")
	}
}

// Whatever the input, a name either fails or is quoted with nothing that
// could end the quote.
func FuzzDbNames(f *testing.F) {
	for _, s := range []string{"wp", "a_b", "a`b", "a'b", "0", "wp_1_2", "x%"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		full, err := dbName("shop_", name)
		if err != nil {
			return
		}
		for _, q := range []func(string) (string, error){ident, grantDB, account} {
			out, err := q(full)
			if err != nil {
				t.Fatalf("checked name %q refused", full)
			}
			inner := out[1 : len(out)-1]
			if strings.HasSuffix(out, "'@'localhost'") {
				inner = strings.TrimSuffix(strings.TrimPrefix(out, "'"), "'@'localhost'")
			}
			if strings.ContainsAny(inner, "`'\"\x00\n\r;% ") {
				t.Fatalf("%q quoted as %q", full, out)
			}
		}
	})
}
