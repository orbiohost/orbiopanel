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

// fakeApps offers Node.js 22 and 24, or none when off is set, and Python
// 3.12 and 3.13 when python is set.
type fakeApps struct {
	agentv1.UnimplementedAgentServiceServer
	off, python, ruby bool
}

func (f *fakeApps) SystemInfo(context.Context, *agentv1.SystemInfoRequest) (*agentv1.SystemInfoResponse, error) {
	r := &agentv1.SystemInfoResponse{Hostname: "test"}
	if !f.off {
		r.NodeVersions = []string{"22", "24"}
	}
	if f.python {
		r.PythonVersions = []string{"3.12", "3.13"}
	}
	if f.ruby {
		r.RubyVersions = []string{"3.4", "4.0"}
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
	for _, u := range []string{"https://user:pw@github.com/a/b", "ext::sh -c id", "https://127.0.0.1/a", "-oProxyCommand=x@github.com:a/b", "git@127.0.0.1:a/b.git"} {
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

func pythonAppBody(name string) map[string]any {
	return map[string]any{
		"name": name, "runtime": "python", "runtime_version": "3.13", "preset": "django",
		"git_url": "https://github.com/acme/blog.git", "git_branch": "main",
		"build_cmd":   "pip install -r requirements.txt && python manage.py collectstatic --noinput",
		"release_cmd": "python manage.py migrate --noinput",
		"start_cmd":   `gunicorn "$(dirname */wsgi.py | head -n 1).wsgi"`, "health_path": "/",
	}
}

func TestPythonApps(t *testing.T) {
	e := newEnvWith(t, &fakeApps{python: true})
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	base := "/api/v1/accounts/" + acc.ID.String() + "/apps"

	p := b.must(200, "GET", "/api/v1/apps/presets", nil)
	if fmt.Sprint(p["runtimes"]) != "[map[runtime:node versions:[22 24]] map[runtime:python versions:[3.12 3.13]] map[runtime:ruby versions:[]]]" {
		t.Fatalf("runtimes = %v", p["runtimes"])
	}
	keys := map[string]bool{}
	for _, x := range p["presets"].([]any) {
		m := x.(map[string]any)
		keys[m["runtime"].(string)+"/"+m["key"].(string)] = true
	}
	for _, k := range []string{"python/python-gunicorn", "python/python-uvicorn", "python/django", "python/custom", "node/custom"} {
		if !keys[k] {
			t.Errorf("preset %s missing from %v", k, keys)
		}
	}

	app := b.must(201, "POST", base, pythonAppBody("blog"))
	if app["runtime"] != "python" || app["runtime_version"] != "3.13" || app["preset"] != "django" {
		t.Fatalf("created %v", app)
	}
	id := app["id"].(string)

	// Presets and versions belong to their runtime; unknown runtimes are refused.
	for _, c := range []struct{ field, val, want string }{
		{"preset", "node-npm", "invalid_app_preset"},
		{"runtime_version", "24", "runtime_version_unavailable"},
		{"runtime_version", "3.11", "runtime_version_unavailable"},
		{"runtime", "php", ""},
	} {
		body := pythonAppBody("bad")
		body[c.field] = c.val
		code, r := b.do("POST", base, body)
		if code != 422 || (c.want != "" && r["detail"] != c.want) {
			t.Errorf("%s=%s: %d %v", c.field, c.val, code, r)
		}
	}
	// A Node.js app cannot take a Python preset or version.
	node := appBodyFor("api")
	node["preset"] = "django"
	if _, r := b.do("POST", base, node); r["detail"] != "invalid_app_preset" {
		t.Errorf("node with django preset: %v", r)
	}

	// The runtime stays; the version and preset can change within it.
	upd := pythonAppBody("ignored")
	delete(upd, "name")
	delete(upd, "runtime")
	upd["runtime_version"], upd["preset"] = "3.12", "python-gunicorn"
	got := b.must(200, "PUT", "/api/v1/apps/"+id, upd)
	if got["runtime"] != "python" || got["runtime_version"] != "3.12" || got["preset"] != "python-gunicorn" {
		t.Fatalf("updated %v", got)
	}
	upd["preset"] = "node-npm"
	if _, r := b.do("PUT", "/api/v1/apps/"+id, upd); r["detail"] != "invalid_app_preset" {
		t.Errorf("python app with node preset: %v", r)
	}
}

func TestPythonAppsOffWithoutImage(t *testing.T) {
	// Node.js only: Python apps are unavailable, the presets say so.
	e := newEnvWith(t, &fakeApps{})
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	p := b.must(200, "GET", "/api/v1/apps/presets", nil)
	if fmt.Sprint(p["runtimes"]) != "[map[runtime:node versions:[22 24]] map[runtime:python versions:[]] map[runtime:ruby versions:[]]]" {
		t.Fatalf("runtimes = %v", p["runtimes"])
	}
	if _, r := b.do("POST", "/api/v1/accounts/"+acc.ID.String()+"/apps", pythonAppBody("blog")); r["detail"] != "apps_unavailable" {
		t.Fatalf("python off: %v", r)
	}
	b.must(201, "POST", "/api/v1/accounts/"+acc.ID.String()+"/apps", appBodyFor("api"))
}

func TestRubyApps(t *testing.T) {
	e := newEnvWith(t, &fakeApps{ruby: true})
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	base := "/api/v1/accounts/" + acc.ID.String() + "/apps"
	p := b.must(200, "GET", "/api/v1/apps/presets", nil)
	var rails map[string]any
	for _, x := range p["presets"].([]any) {
		if m := x.(map[string]any); m["runtime"] == "ruby" && m["key"] == "rails" {
			rails = m
		}
	}
	if rails == nil || rails["health_path"] != "/up" || rails["release_cmd"] != "bundle exec rails db:migrate" {
		t.Fatalf("rails preset = %v", rails)
	}
	body := map[string]any{
		"name": "store", "runtime": "ruby", "runtime_version": "4.0", "preset": "rails",
		"git_url": "https://github.com/acme/store.git", "git_branch": "main",
		"build_cmd": rails["build_cmd"], "release_cmd": rails["release_cmd"], "start_cmd": rails["start_cmd"], "health_path": "/up",
	}
	app := b.must(201, "POST", base, body)
	if app["runtime"] != "ruby" || app["runtime_version"] != "4.0" || app["health_path"] != "/up" {
		t.Fatalf("created %v", app)
	}
	body["name"], body["runtime_version"] = "old", "3.3"
	if _, r := b.do("POST", base, body); r["detail"] != "runtime_version_unavailable" {
		t.Errorf("ruby 3.3: %v", r)
	}
	body["runtime_version"], body["preset"] = "4.0", "django"
	if _, r := b.do("POST", base, body); r["detail"] != "invalid_app_preset" {
		t.Errorf("ruby with django: %v", r)
	}
}
