//go:build integration

package httpapi

import (
	"context"
	"regexp"
	"sync"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// fakeDatabases is an in-memory MariaDB behind the agent's database RPCs,
// keyed by short name (the agent adds the account prefix). The agent's own
// tests run the real statements.
type fakeDatabases struct {
	agentv1.UnimplementedAgentServiceServer
	mu     sync.Mutex
	dbs    map[string]uint64           // name -> size
	users  map[string]int              // name -> password generation
	access map[string]agentv1.DbAccess // user + "/" + db
	// failUser makes SetDbAccess fail for that user; failAll fails every call.
	failUser string
	failAll  bool
	calls    int
}

func newFakeDatabases() *fakeDatabases {
	return &fakeDatabases{dbs: map[string]uint64{}, users: map[string]int{}, access: map[string]agentv1.DbAccess{}}
}

func (f *fakeDatabases) begin() (func(), error) {
	f.mu.Lock()
	f.calls++
	if f.failAll {
		f.mu.Unlock()
		return nil, status.Error(codes.FailedPrecondition, "databases_unavailable")
	}
	return f.mu.Unlock, nil
}

func (f *fakeDatabases) CreateDatabase(_ context.Context, r *agentv1.CreateDatabaseRequest) (*agentv1.CreateDatabaseResponse, error) {
	done, err := f.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	if _, ok := f.dbs[r.GetName()]; ok {
		return nil, status.Error(codes.AlreadyExists, "db_exists")
	}
	f.dbs[r.GetName()] = 0
	return &agentv1.CreateDatabaseResponse{Database: r.GetAccount().GetName() + "_" + r.GetName()}, nil
}

func (f *fakeDatabases) DropDatabase(_ context.Context, r *agentv1.DropDatabaseRequest) (*agentv1.DropDatabaseResponse, error) {
	done, err := f.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	if _, ok := f.dbs[r.GetName()]; !ok {
		return nil, status.Error(codes.NotFound, "db_not_found")
	}
	delete(f.dbs, r.GetName())
	return &agentv1.DropDatabaseResponse{Dropped: true}, nil
}

func (f *fakeDatabases) CreateDbUser(_ context.Context, r *agentv1.CreateDbUserRequest) (*agentv1.CreateDbUserResponse, error) {
	done, err := f.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	if _, ok := f.users[r.GetName()]; ok {
		return nil, status.Error(codes.AlreadyExists, "db_user_exists")
	}
	f.users[r.GetName()] = 1
	return &agentv1.CreateDbUserResponse{User: r.GetAccount().GetName() + "_" + r.GetName(), Password: "PASSWORDAAAAAAAAAAAAAAAAA1"}, nil
}

func (f *fakeDatabases) ResetDbUserPassword(_ context.Context, r *agentv1.ResetDbUserPasswordRequest) (*agentv1.ResetDbUserPasswordResponse, error) {
	done, err := f.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	if _, ok := f.users[r.GetName()]; !ok {
		return nil, status.Error(codes.NotFound, "db_user_not_found")
	}
	f.users[r.GetName()]++
	return &agentv1.ResetDbUserPasswordResponse{Password: "PASSWORDBBBBBBBBBBBBBBBBB2"}, nil
}

func (f *fakeDatabases) DropDbUser(_ context.Context, r *agentv1.DropDbUserRequest) (*agentv1.DropDbUserResponse, error) {
	done, err := f.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	if _, ok := f.users[r.GetName()]; !ok {
		return nil, status.Error(codes.NotFound, "db_user_not_found")
	}
	delete(f.users, r.GetName())
	return &agentv1.DropDbUserResponse{Dropped: true}, nil
}

func (f *fakeDatabases) SetDbAccess(_ context.Context, r *agentv1.SetDbAccessRequest) (*agentv1.SetDbAccessResponse, error) {
	done, err := f.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	if r.GetUser() == f.failUser {
		return nil, status.Error(codes.Internal, "boom")
	}
	f.access[r.GetUser()+"/"+r.GetDatabase()] = r.GetAccess()
	return &agentv1.SetDbAccessResponse{}, nil
}

func (f *fakeDatabases) ListDatabases(_ context.Context, _ *agentv1.ListDatabasesRequest) (*agentv1.ListDatabasesResponse, error) {
	done, err := f.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	out := &agentv1.ListDatabasesResponse{}
	for n, size := range f.dbs {
		out.Databases = append(out.Databases, &agentv1.DatabaseInfo{Name: n, SizeBytes: size})
	}
	return out, nil
}

func (f *fakeDatabases) state(key string) agentv1.DbAccess {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.access[key]
}

func TestDatabasesLifecycle(t *testing.T) {
	agent := newFakeDatabases()
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	base := "/api/v1/accounts/" + acc.ID.String()

	db := b.must(201, "POST", base+"/databases", map[string]any{"name": "wp"})
	if db["name"] != acc.Name+"_wp" {
		t.Fatalf("created %v", db)
	}
	dbID := db["id"].(string)
	if _, dup := b.do("POST", base+"/databases", map[string]any{"name": "wp"}); dup["detail"] != "db_exists" {
		t.Fatalf("duplicate = %v", dup)
	}
	b.must(422, "POST", base+"/databases", map[string]any{"name": "Bad-Name"})
	b.must(422, "POST", base+"/databases", map[string]any{"name": "_x"})

	u := b.must(201, "POST", base+"/db-users", map[string]any{"name": "app"})
	if u["password"] != "PASSWORDAAAAAAAAAAAAAAAAA1" || u["user"].(map[string]any)["name"] != acc.Name+"_app" {
		t.Fatalf("user = %v", u)
	}
	userID := u["user"].(map[string]any)["id"].(string)
	// The password is not stored anywhere in the panel.
	var stored int
	if err := e.pool.QueryRow(context.Background(),
		"SELECT count(*) FROM audit_log WHERE metadata::text LIKE '%PASSWORDAAAA%'").Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("password in the audit log: %d %v", stored, err)
	}

	g := b.must(200, "PUT", "/api/v1/databases/"+dbID+"/grants", map[string]any{"grants": []any{map[string]any{"user_id": userID, "access": "all"}}})
	if gs := g["grants"].([]any); len(gs) != 1 || gs[0].(map[string]any)["access"] != "all" {
		t.Fatalf("grants = %v", g)
	}
	if agent.state("app/wp") != agentv1.DbAccess_DB_ACCESS_ALL {
		t.Fatal("agent was not given ALL")
	}
	b.must(200, "PUT", "/api/v1/databases/"+dbID+"/grants", map[string]any{"grants": []any{map[string]any{"user_id": userID, "access": "read_only"}}})
	if agent.state("app/wp") != agentv1.DbAccess_DB_ACCESS_READ_ONLY {
		t.Fatal("agent was not given READ_ONLY")
	}
	users := b.must(200, "GET", base+"/db-users", nil)["items"].([]any)
	if gs := users[0].(map[string]any)["grants"].([]any); len(gs) != 1 || gs[0].(map[string]any)["database_name"] != acc.Name+"_wp" {
		t.Fatalf("user grants = %v", users)
	}
	b.must(200, "PUT", "/api/v1/databases/"+dbID+"/grants", map[string]any{"grants": []any{}})
	if agent.state("app/wp") != agentv1.DbAccess_DB_ACCESS_NONE {
		t.Fatal("access was not removed")
	}
	if _, bad := b.do("PUT", "/api/v1/databases/"+dbID+"/grants", map[string]any{"grants": []any{
		map[string]any{"user_id": userID, "access": "all"}, map[string]any{"user_id": userID, "access": "read_only"},
	}}); bad["detail"] != "duplicate_db_user" {
		t.Fatalf("duplicate grant = %v", bad)
	}

	if r := b.must(200, "POST", "/api/v1/db-users/"+userID+"/password", nil); r["password"] != "PASSWORDBBBBBBBBBBBBBBBBB2" {
		t.Fatalf("reset = %v", r)
	}

	agent.mu.Lock()
	agent.dbs["wp"] = 123456
	agent.mu.Unlock()
	list := b.must(200, "GET", base+"/databases", nil)
	if items := list["items"].([]any); len(items) != 1 || items[0].(map[string]any)["size_bytes"] != float64(123456) {
		t.Fatalf("list = %v", list)
	}
	if list["limit"] != float64(maxDatabasesPerAccount) {
		t.Fatalf("limit = %v", list["limit"])
	}

	b.must(204, "DELETE", "/api/v1/db-users/"+userID, nil)
	b.must(204, "DELETE", "/api/v1/databases/"+dbID, nil)
	if len(agent.dbs) != 0 || len(agent.users) != 0 {
		t.Fatalf("left on the server: %v %v", agent.dbs, agent.users)
	}
	b.must(404, "DELETE", "/api/v1/databases/"+dbID, nil)
	for _, a := range []string{"db.create", "db.drop"} {
		if e.auditCount(a, dbID) != 1 {
			t.Errorf("audit %s missing", a)
		}
	}
	for _, a := range []string{"db.user.create", "db.user.password_reset", "db.user.drop"} {
		if e.auditCount(a, userID) != 1 {
			t.Errorf("audit %s missing", a)
		}
	}
	if e.auditCount("db.grants.set", dbID) != 3 {
		t.Errorf("grant changes audited %d times, want 3", e.auditCount("db.grants.set", dbID))
	}
}

func TestDatabasesAccessRules(t *testing.T) {
	agent := newFakeDatabases()
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	base := "/api/v1/accounts/" + acc.ID.String()
	b := e.browser()
	b.login(email)
	dbID := b.must(201, "POST", base+"/databases", map[string]any{"name": "wp"})["id"].(string)
	userID := b.must(201, "POST", base+"/db-users", map[string]any{"name": "app"})["user"].(map[string]any)["id"].(string)

	// Another customer sees nothing and changes nothing.
	otherOwner, otherEmail := e.createUser(authz.RoleUser)
	ob := e.browser()
	ob.login(otherEmail)
	ob.must(404, "GET", base+"/databases", nil)
	ob.must(404, "GET", base+"/db-users", nil)
	ob.must(404, "POST", base+"/databases", map[string]any{"name": "x"})
	ob.must(404, "DELETE", "/api/v1/databases/"+dbID, nil)
	ob.must(404, "PUT", "/api/v1/databases/"+dbID+"/grants", map[string]any{"grants": []any{}})
	ob.must(404, "POST", "/api/v1/db-users/"+userID+"/password", nil)
	ob.must(404, "DELETE", "/api/v1/db-users/"+userID, nil)
	anon := e.browser()
	anon.must(401, "GET", base+"/databases", nil)

	// A user from another account cannot be granted this database.
	otherAcc := e.createAccount(otherOwner.ID)
	foreign := ob.must(201, "POST", "/api/v1/accounts/"+otherAcc.ID.String()+"/db-users", map[string]any{"name": "app2"})["user"].(map[string]any)["id"].(string)
	if _, r := b.do("PUT", "/api/v1/databases/"+dbID+"/grants", map[string]any{"grants": []any{map[string]any{"user_id": foreign, "access": "all"}}}); r["detail"] != "db_user_not_found" {
		t.Fatalf("foreign user grant = %v", r)
	}

	// limits.databases caps the count.
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `UPDATE hosting_accounts SET limits = '{"databases": 1}' WHERE id = $1`, acc.ID); err != nil {
		t.Fatal(err)
	}
	if _, r := b.do("POST", base+"/databases", map[string]any{"name": "second"}); r["detail"] != "db_limit_reached" {
		t.Fatalf("over limit = %v", r)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE hosting_accounts SET limits = '{}' WHERE id = $1`, acc.ID); err != nil {
		t.Fatal(err)
	}

	// The agent refusing leaves no row behind.
	agent.mu.Lock()
	agent.failAll = true
	agent.mu.Unlock()
	if c, r := b.do("POST", base+"/databases", map[string]any{"name": "second"}); c != 503 || r["detail"] != "databases_unavailable" {
		t.Fatalf("agent down = %d %v", c, r)
	}
	if n, _ := e.q.CountCustomerDatabases(ctx, acc.ID); n != 1 {
		t.Fatalf("%d databases stored, want 1", n)
	}
	// The list still answers, with the last sizes measured.
	if items := b.must(200, "GET", base+"/databases", nil)["items"].([]any); len(items) != 1 {
		t.Fatalf("list while agent is down = %v", items)
	}
	agent.mu.Lock()
	agent.failAll = false
	agent.mu.Unlock()

	// Suspended: read-only. Deleting: nothing.
	if _, err := e.q.SetHostingAccountState(ctx, sqlc.SetHostingAccountStateParams{ID: acc.ID, Status: "suspended", DesiredStatus: "suspended"}); err != nil {
		t.Fatal(err)
	}
	b.must(200, "GET", base+"/databases", nil)
	if _, r := b.do("POST", "/api/v1/db-users/"+userID+"/password", nil); r["detail"] != "account_suspended" {
		t.Fatalf("suspended reset = %v", r)
	}
	if _, err := e.q.SetHostingAccountState(ctx, sqlc.SetHostingAccountStateParams{ID: acc.ID, Status: "deleting", DesiredStatus: "deleted"}); err != nil {
		t.Fatal(err)
	}
	if _, r := b.do("GET", base+"/databases", nil); r["detail"] != "account_deleting" {
		t.Fatalf("deleting read = %v", r)
	}
}

// When one grant change fails on the server, the ones already made are
// undone and nothing is stored.
func TestDatabaseGrantsRollBack(t *testing.T) {
	agent := newFakeDatabases()
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	base := "/api/v1/accounts/" + acc.ID.String()
	b := e.browser()
	b.login(email)
	dbID := b.must(201, "POST", base+"/databases", map[string]any{"name": "wp"})["id"].(string)
	// Users are listed by name, so "a" changes before "b".
	ua := b.must(201, "POST", base+"/db-users", map[string]any{"name": "a"})["user"].(map[string]any)["id"].(string)
	ub := b.must(201, "POST", base+"/db-users", map[string]any{"name": "b"})["user"].(map[string]any)["id"].(string)

	agent.mu.Lock()
	agent.failUser = "b"
	agent.mu.Unlock()
	c, r := b.do("PUT", "/api/v1/databases/"+dbID+"/grants", map[string]any{"grants": []any{
		map[string]any{"user_id": ua, "access": "all"}, map[string]any{"user_id": ub, "access": "all"},
	}})
	if c != 502 || r["detail"] != "agent_error" {
		t.Fatalf("failed change = %d %v", c, r)
	}
	if agent.state("a/wp") != agentv1.DbAccess_DB_ACCESS_NONE {
		t.Fatalf("a's access was not undone: %v", agent.state("a/wp"))
	}
	db := b.must(200, "GET", base+"/databases", nil)["items"].([]any)[0].(map[string]any)
	if gs := db["grants"].([]any); len(gs) != 0 {
		t.Fatalf("grants stored after a failure: %v", gs)
	}
	if e.auditCount("db.grants.set", dbID) != 1 {
		t.Fatal("the failed change was not audited")
	}
}

func TestDatabaseExportImportStartJobs(t *testing.T) {
	agent := newFakeDatabases()
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	dbID := b.must(201, "POST", "/api/v1/accounts/"+acc.ID.String()+"/databases", map[string]any{"name": "wp"})["id"].(string)

	ex := b.must(202, "POST", "/api/v1/databases/"+dbID+"/export", nil)
	path, _ := ex["path"].(string)
	if !regexp.MustCompile(`^backups/databases/` + acc.Name + `_wp-\d{8}-\d{6}\.sql\.gz$`).MatchString(path) {
		t.Fatalf("export path %q", path)
	}
	if job := ex["job"].(map[string]any); job["kind"] != "database:export" || job["status"] != "queued" {
		t.Fatalf("export job %v", job)
	}

	for _, bad := range []string{"x.txt", "../x.sql", "dump.gz", ""} {
		if c, r := b.do("POST", "/api/v1/databases/"+dbID+"/import", map[string]any{"path": bad}); c != 422 {
			t.Errorf("import %q: %d %v", bad, c, r)
		}
	}
	im := b.must(202, "POST", "/api/v1/databases/"+dbID+"/import", map[string]any{"path": "/uploads/site.sql.gz"})
	if im["path"] != "uploads/site.sql.gz" || im["job"].(map[string]any)["kind"] != "database:import" {
		t.Fatalf("import %v", im)
	}
	if e.auditCount("db.export", dbID) != 1 || e.auditCount("db.import", dbID) != 1 {
		t.Fatal("export/import not audited")
	}

	// Another customer cannot start either.
	_, otherEmail := e.createUser(authz.RoleUser)
	ob := e.browser()
	ob.login(otherEmail)
	ob.must(404, "POST", "/api/v1/databases/"+dbID+"/export", nil)
	ob.must(404, "POST", "/api/v1/databases/"+dbID+"/import", map[string]any{"path": "a.sql"})
}
