//go:build integration

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"testing"

	"github.com/google/uuid"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// createLiveSite inserts an active site with one domain, as an apply job
// would leave it (PHP sites need the agent to create through the API).
func (e *env) createLiveSite(accountID uuid.UUID, php string) sqlc.Site {
	e.t.Helper()
	ctx := context.Background()
	domain := uniqueDomain()
	var pv *string
	if php != "" {
		pv = &php
	}
	site, err := e.q.CreateSite(ctx, sqlc.CreateSiteParams{AccountID: accountID, DocRoot: "sites/" + domain + "/public", PhpVersion: pv})
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.q.CreateDomain(ctx, sqlc.CreateDomainParams{SiteID: site.ID, Name: domain, IsPrimary: true}); err != nil {
		e.t.Fatal(err)
	}
	e.finishJob(accountID)
	site, err = e.q.GetSite(ctx, site.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return site
}

func TestWordPressInstallAndToolkit(t *testing.T) {
	e := newEnv(t)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	site := e.createLiveSite(acc.ID, "8.4")
	b := e.browser()
	b.login(email)
	base := "/api/v1/sites/" + site.ID.String() + "/wordpress"

	got := b.must(200, "GET", base, nil)
	if _, ok := got["install"]; ok || got["can_install"] != true {
		t.Fatalf("before install: %v", got)
	}
	// The toolkit needs an install.
	b.must(409, "POST", base+"/scan", nil)

	valid := map[string]any{"title": "My blog", "admin_user": "editor", "admin_email": "me@example.com"}
	for name, edit := range map[string]func(m map[string]any){
		"guessable user":   func(m map[string]any) { m["admin_user"] = "admin" },
		"user with space":  func(m map[string]any) { m["admin_user"] = "a b" },
		"bad email":        func(m map[string]any) { m["admin_email"] = "nope" },
		"empty title":      func(m map[string]any) { m["title"] = " " },
		"control in title": func(m map[string]any) { m["title"] = "a\x07b" },
		"unknown locale":   func(m map[string]any) { m["locale"] = "xx_XX" },
	} {
		body := map[string]any{}
		for k, v := range valid {
			body[k] = v
		}
		edit(body)
		if c, r := b.do("POST", base, body); c != 422 {
			t.Errorf("%s: %d %v", name, c, r)
		}
	}

	out := b.must(202, "POST", base, valid)
	pw, _ := out["admin_password"].(string)
	if !regexp.MustCompile(`^[A-Za-z0-9]{24}$`).MatchString(pw) || out["admin_user"] != "editor" {
		t.Fatalf("install = %v", out)
	}
	job := out["job"].(map[string]any)
	if job["kind"] != "wordpress:install" || out["install"].(map[string]any)["status"] != "installing" {
		t.Fatalf("install = %v", out)
	}
	// The queued task carries the password sealed, never in the clear.
	keys, err := e.jobs.Keys(context.Background(), "asynq:*"+job["id"].(string)+"*").Result()
	if err != nil || len(keys) == 0 {
		t.Fatalf("queued task not found: %v %v", keys, err)
	}
	for _, k := range keys {
		if typ, _ := e.jobs.Type(context.Background(), k).Result(); typ != "hash" {
			continue
		}
		vals, _ := e.jobs.HGetAll(context.Background(), k).Result()
		for _, v := range vals {
			if bytes.Contains([]byte(v), []byte(pw)) {
				t.Fatal("the admin password is in the queue in the clear")
			}
		}
	}
	if e.auditCount("wp.install", site.ID.String()) != 1 {
		t.Fatal("install not audited")
	}
	// The password is shown once: reading the install never returns it.
	got = b.must(200, "GET", base, nil)
	if inst := got["install"].(map[string]any); inst["status"] != "installing" || got["can_install"] == true {
		t.Fatalf("while installing: %v", got)
	}
	if raw, _ := json.Marshal(got); bytes.Contains(raw, []byte(pw)) {
		t.Fatal("GET returned the password")
	}
	b.must(409, "POST", base, valid)
	b.must(409, "POST", base+"/purge", nil)

	// What the worker records on success.
	inst, err := e.q.GetWordpressInstallForSite(context.Background(), site.ID)
	if err != nil {
		t.Fatal(err)
	}
	scan := []byte(`{"update_version":"7.3","plugins":[{"name":"akismet","title":"Akismet","status":"inactive","version":"5.7","update_version":"5.8"}],"themes":[],"lscache_active":true}`)
	if err := e.q.FinishWordpressInstall(context.Background(), sqlc.FinishWordpressInstallParams{ID: inst.ID, Version: "7.2", LscacheEnabled: true, LastScan: scan}); err != nil {
		t.Fatal(err)
	}
	got = b.must(200, "GET", base, nil)
	wp := got["install"].(map[string]any)
	if wp["version"] != "7.2" || wp["update_version"] != "7.3" || wp["lscache_enabled"] != true ||
		len(wp["plugins"].([]any)) != 1 || len(wp["themes"].([]any)) != 0 {
		t.Fatalf("active install = %v", wp)
	}

	for name, body := range map[string]map[string]any{
		"nothing":     {},
		"option slug": {"plugins": []string{"--require=/tmp/x.php"}},
		"path slug":   {"themes": []string{"../x"}},
	} {
		if c, r := b.do("POST", base+"/update", body); c != 422 {
			t.Errorf("update %s: %d %v", name, c, r)
		}
	}
	for path, kind := range map[string]string{
		"/scan": "wordpress:scan", "/purge": "wordpress:purge",
	} {
		if j := b.must(202, "POST", base+path, nil)["job"].(map[string]any); j["kind"] != kind {
			t.Fatalf("%s job = %v", path, j)
		}
	}
	if j := b.must(202, "POST", base+"/update", map[string]any{"core": true, "plugins": []string{"akismet"}})["job"].(map[string]any); j["kind"] != "wordpress:update" {
		t.Fatalf("update job = %v", j)
	}
	if j := b.must(202, "POST", base+"/lscache", map[string]any{"enabled": false})["job"].(map[string]any); j["kind"] != "wordpress:lscache" {
		t.Fatalf("lscache job = %v", j)
	}
	if e.auditCount("wp.update", site.ID.String()) != 1 || e.auditCount("wp.lscache", site.ID.String()) != 1 {
		t.Fatal("toolkit actions not audited")
	}

	// Someone else's site does not exist for this user.
	_, otherEmail := e.createUser(authz.RoleUser)
	ob := e.browser()
	ob.login(otherEmail)
	ob.must(404, "GET", base, nil)
	ob.must(404, "POST", base+"/purge", nil)
	ob.must(404, "POST", base, valid)
}

func TestWordPressNeedsPHP(t *testing.T) {
	e := newEnv(t)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	site := e.createLiveSite(acc.ID, "")
	b := e.browser()
	b.login(email)
	base := "/api/v1/sites/" + site.ID.String() + "/wordpress"
	got := b.must(200, "GET", base, nil)
	if got["can_install"] != false || got["blocker"] != "wp_needs_php" {
		t.Fatalf("static site: %v", got)
	}
	c, r := b.do("POST", base, map[string]any{"title": "x", "admin_user": "editor", "admin_email": "me@example.com"})
	if c != 409 || r["detail"] != "wp_needs_php" {
		t.Fatalf("install on a static site: %d %v", c, r)
	}
}
