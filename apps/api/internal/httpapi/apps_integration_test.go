//go:build integration

package httpapi

import (
	"context"
	"fmt"
	"strings"
	"testing"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// fakeApps offers Node.js 22 and 24, or none when off is set.
type fakeApps struct {
	agentv1.UnimplementedAgentServiceServer
	off bool
}

func (f *fakeApps) SystemInfo(context.Context, *agentv1.SystemInfoRequest) (*agentv1.SystemInfoResponse, error) {
	r := &agentv1.SystemInfoResponse{Hostname: "test"}
	if !f.off {
		r.NodeVersions = []string{"22", "24"}
	}
	return r, nil
}

func appBodyFor(name string) map[string]any {
	return map[string]any{
		"name": name, "runtime": "node", "runtime_version": "24", "preset": "node-npm",
		"git_url": "https://github.com/acme/shop-api.git", "git_branch": "main",
		"build_cmd": "npm ci && npm run build --if-present", "release_cmd": "",
		"start_cmd": "npm start  ", "health_path": "",
	}
}

func TestAppLifecycle(t *testing.T) {
	agent := &fakeApps{}
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	base := "/api/v1/accounts/" + acc.ID.String() + "/apps"

	p := b.must(200, "GET", "/api/v1/apps/presets", nil)
	if len(p["presets"].([]any)) < 3 || fmt.Sprint(p["node_versions"]) != "[22 24]" {
		t.Fatalf("presets = %v", p)
	}

	app := b.must(201, "POST", base, appBodyFor("shop-api"))
	if app["status"] != "new" || app["start_cmd"] != "npm start" || app["health_path"] != "/" || app["runtime_version"] != "24" {
		t.Fatalf("created %v", app)
	}
	id := app["id"].(string)
	b.must(409, "POST", base, appBodyFor("shop-api"))

	for field, bad := range map[string]any{
		"name": "Shop", "git_url": "file:///etc/passwd", "git_branch": "--upload-pack=id",
		"start_cmd": "a\nb", "health_path": "health", "preset": "rails", "runtime_version": "18",
	} {
		body := appBodyFor("bad-" + field[:3])
		body[field] = bad
		if c, r := b.do("POST", base, body); c != 422 {
			t.Errorf("%s=%v: %d %v", field, bad, c, r)
		}
	}
	for _, u := range []string{"https://user:pw@github.com/a/b", "ext::sh -c id", "https://127.0.0.1/a", "git@github.com:a/b.git"} {
		body := appBodyFor("bad-url")
		body["git_url"] = u
		if _, r := b.do("POST", base, body); r["detail"] != "invalid_git_url" {
			t.Errorf("git_url %q: %v", u, r)
		}
	}

	upd := appBodyFor("ignored")
	delete(upd, "name")
	delete(upd, "runtime")
	upd["runtime_version"], upd["git_branch"] = "22", "release/2"
	got := b.must(200, "PUT", "/api/v1/apps/"+id, upd)
	if got["runtime_version"] != "22" || got["git_branch"] != "release/2" || got["name"] != "shop-api" {
		t.Fatalf("updated %v", got)
	}
	list := b.must(200, "GET", base, nil)
	if len(list["items"].([]any)) != 1 || list["limit"].(float64) != 10 {
		t.Fatalf("list %v", list)
	}

	// Someone else cannot see or change it.
	_, otherEmail := e.createUser(authz.RoleUser)
	ob := e.browser()
	ob.login(otherEmail)
	ob.must(404, "GET", "/api/v1/apps/"+id, nil)
	ob.must(404, "DELETE", "/api/v1/apps/"+id, nil)
	ob.must(404, "GET", base, nil)

	// The account's limit.
	if _, err := e.pool.Exec(context.Background(), `UPDATE hosting_accounts SET limits = '{"apps": 2}' WHERE id = $1`, acc.ID); err != nil {
		t.Fatal(err)
	}
	b.must(201, "POST", base, appBodyFor("second"))
	if _, r := b.do("POST", base, appBodyFor("third")); r["detail"] != "app_limit_reached" {
		t.Fatalf("limit: %v", r)
	}

	// Commands are not in the audit log, only a hash.
	var meta string
	if err := e.pool.QueryRow(context.Background(),
		`SELECT metadata::text FROM audit_log WHERE action = 'app.create' AND target_id = $1`, id).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"npm ci", "npm start"} {
		if strings.Contains(meta, s) {
			t.Fatalf("audit holds a command: %s", meta)
		}
	}

	b.must(204, "DELETE", "/api/v1/apps/"+id, nil)
	b.must(404, "GET", "/api/v1/apps/"+id, nil)

	// Suspended accounts are read-only.
	if _, err := e.q.SetHostingAccountState(context.Background(), sqlc.SetHostingAccountStateParams{
		ID: acc.ID, Status: "suspended", DesiredStatus: "suspended",
	}); err != nil {
		t.Fatal(err)
	}
	b.must(200, "GET", base, nil)
	if _, r := b.do("POST", base, appBodyFor("fourth")); r["detail"] != "account_suspended" {
		t.Fatalf("suspended: %v", r)
	}
}

func TestAppsOffWithoutImage(t *testing.T) {
	e := newEnvWith(t, &fakeApps{off: true})
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	p := b.must(200, "GET", "/api/v1/apps/presets", nil)
	if len(p["node_versions"].([]any)) != 0 {
		t.Fatalf("presets = %v", p)
	}
	if _, r := b.do("POST", "/api/v1/accounts/"+acc.ID.String()+"/apps", appBodyFor("shop")); r["detail"] != "apps_unavailable" {
		t.Fatalf("off: %v", r)
	}
}
