//go:build integration

package httpapi

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// createAccount inserts an active hosting account directly, as if its
// apply job had finished. Names are unique per test run.
func (e *env) createAccount(owner uuid.UUID) sqlc.HostingAccount {
	e.t.Helper()
	ctx := context.Background()
	name := "t" + uuid.NewString()[:8] // must start with a letter
	a, err := e.q.CreateHostingAccount(ctx, sqlc.CreateHostingAccountParams{OwnerID: owner, Name: name})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = e.q.DeleteHostingAccount(context.Background(), a.ID) })
	return e.finishJob(a.ID)
}

// finishJob does what a successful apply job does to the database.
func (e *env) finishJob(accountID uuid.UUID) sqlc.HostingAccount {
	e.t.Helper()
	ctx := context.Background()
	if err := e.q.ActivateSites(ctx, accountID); err != nil {
		e.t.Fatal(err)
	}
	if err := e.q.DeleteRemovedSites(ctx, accountID); err != nil {
		e.t.Fatal(err)
	}
	a, err := e.q.SetHostingAccountState(ctx, sqlc.SetHostingAccountStateParams{ID: accountID, Status: "active", DesiredStatus: "active"})
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

func uniqueDomain() string { return "it-" + uuid.NewString()[:8] + ".example.com" }

func TestSiteLifecycle(t *testing.T) {
	e := newEnv(t)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)

	domain := uniqueDomain()
	// php_version "" = static site, so the test needs no agent.
	out := b.must(202, "POST", "/api/v1/accounts/"+acc.ID.String()+"/sites",
		map[string]any{"domain": " " + domain + ". ", "add_www": true, "php_version": ""})
	site := out["site"].(map[string]any)
	siteID := site["id"].(string)
	if site["primary_domain"] != domain || site["doc_root"] != "sites/"+domain+"/public" ||
		site["status"] != "provisioning" || site["domain_count"] != float64(2) || site["php_version"] != "" {
		t.Fatalf("created site = %v", site)
	}
	if job := out["job"].(map[string]any); job["kind"] != "account:apply" {
		t.Fatalf("job = %v", job)
	}

	// One change per account at a time.
	b.must(409, "POST", "/api/v1/accounts/"+acc.ID.String()+"/sites",
		map[string]any{"domain": uniqueDomain(), "php_version": ""})
	e.finishJob(acc.ID)

	detail := b.must(200, "GET", "/api/v1/sites/"+siteID, nil)
	domains := detail["domains"].([]any)
	if len(domains) != 2 || detail["site"].(map[string]any)["status"] != "active" {
		t.Fatalf("detail = %v", detail)
	}
	var primaryID, wwwID string
	for _, d := range domains {
		m := d.(map[string]any)
		switch {
		case m["name"] == domain && m["is_primary"] == true:
			primaryID = m["id"].(string)
		case m["name"] == "www."+domain && m["is_primary"] == false:
			wwwID = m["id"].(string)
		}
	}
	if primaryID == "" || wwwID == "" {
		t.Fatalf("domains = %v", domains)
	}

	// A name can belong to one site only, server-wide.
	acc2 := e.createAccount(owner.ID)
	b.must(409, "POST", "/api/v1/accounts/"+acc2.ID.String()+"/sites", map[string]any{"domain": "WWW." + domain, "php_version": ""})

	// Domains: the primary cannot be removed; another can be made primary
	// (a job, since redirects change at the edge), then the old primary can go.
	b.must(409, "DELETE", "/api/v1/domains/"+primaryID, nil)
	if s := b.must(202, "POST", "/api/v1/domains/"+wwwID+"/primary", nil)["site"].(map[string]any); s["status"] != "provisioning" {
		t.Fatalf("make primary: %v", s)
	}
	e.finishJob(acc.ID)
	for _, d := range b.must(200, "GET", "/api/v1/sites/"+siteID, nil)["domains"].([]any) {
		m := d.(map[string]any)
		if (m["id"] == wwwID) != (m["is_primary"] == true) || (m["id"] == wwwID && m["redirect_to_primary"] != false) {
			t.Fatalf("after make primary: %v", m)
		}
	}
	out = b.must(202, "DELETE", "/api/v1/domains/"+primaryID, nil)
	if s := out["site"].(map[string]any); s["primary_domain"] != "www."+domain || s["domain_count"] != float64(1) {
		t.Fatalf("after removing a domain: %v", s)
	}
	e.finishJob(acc.ID)

	// Add an internationalised name: stored in punycode, shown in Unicode.
	b.must(202, "POST", "/api/v1/sites/"+siteID+"/domains", map[string]any{"name": "münchen-" + uuid.NewString()[:6] + ".de"})
	e.finishJob(acc.ID)
	detail = b.must(200, "GET", "/api/v1/sites/"+siteID, nil)
	found := false
	for _, d := range detail["domains"].([]any) {
		m := d.(map[string]any)
		if strings.HasPrefix(m["name"].(string), "xn--") && strings.HasPrefix(m["display_name"].(string), "münchen-") {
			found = true
		}
	}
	if !found {
		t.Fatalf("IDN not stored as punycode: %v", detail["domains"])
	}

	// Update: document root is validated; reserved and escaping paths are refused.
	for _, bad := range []string{"../etc", "logs", ".git", "a//b"} {
		b.must(422, "PATCH", "/api/v1/sites/"+siteID, map[string]any{"doc_root": bad})
	}
	out = b.must(202, "PATCH", "/api/v1/sites/"+siteID, map[string]any{"doc_root": "public_html"})
	if s := out["site"].(map[string]any); s["doc_root"] != "public_html" || s["status"] != "provisioning" {
		t.Fatalf("after update: %v", s)
	}
	e.finishJob(acc.ID)

	// Delete: the primary domain must be typed.
	b.must(422, "DELETE", "/api/v1/sites/"+siteID, map[string]any{"confirm": "nope.example.com"})
	out = b.must(202, "DELETE", "/api/v1/sites/"+siteID, map[string]any{"confirm": "www." + domain})
	if s := out["site"].(map[string]any); s["status"] != "deleting" {
		t.Fatalf("after delete: %v", s)
	}
	// While the job runs the account is busy; afterwards the site is gone.
	b.must(409, "POST", "/api/v1/sites/"+siteID+"/domains", map[string]any{"name": uniqueDomain()})
	e.finishJob(acc.ID)
	b.must(404, "GET", "/api/v1/sites/"+siteID, nil)
}

func TestSiteInputValidation(t *testing.T) {
	e := newEnv(t)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	path := "/api/v1/accounts/" + acc.ID.String() + "/sites"
	for _, d := range []string{"localhost", "*.example.com", "1.2.3.4", "a.com\n}", "exa mple.com", "http://x.com", "x.com:80"} {
		if code, out := b.do("POST", path, map[string]any{"domain": d, "php_version": ""}); code != 422 {
			t.Errorf("domain %q: got %d %v", d, code, out)
		}
	}
	// The panel's own host name is not available to sites.
	if code, out := b.do("POST", path, map[string]any{"domain": "localhost.", "php_version": ""}); code != 422 {
		t.Errorf("panel host: got %d %v", code, out)
	}
	if code, out := b.do("POST", path, map[string]any{"domain": uniqueDomain(), "php_version": "", "doc_root": "../x"}); code != 422 {
		t.Errorf("doc root escape: got %d %v", code, out)
	}
	// A refused request leaves the account free for the next change.
	b.must(202, "POST", path, map[string]any{"domain": uniqueDomain(), "php_version": ""})
}

func TestSitesAreScopedToTheirOwner(t *testing.T) {
	e := newEnv(t)
	alice, aliceEmail := e.createUser(authz.RoleUser)
	_, bobEmail := e.createUser(authz.RoleUser)
	acc := e.createAccount(alice.ID)
	a, bob := e.browser(), e.browser()
	a.login(aliceEmail)
	bob.login(bobEmail)

	out := a.must(202, "POST", "/api/v1/accounts/"+acc.ID.String()+"/sites", map[string]any{"domain": uniqueDomain(), "php_version": ""})
	siteID := out["site"].(map[string]any)["id"].(string)
	e.finishJob(acc.ID)
	detail := a.must(200, "GET", "/api/v1/sites/"+siteID, nil)
	domainID := detail["domains"].([]any)[0].(map[string]any)["id"].(string)

	// Bob sees nothing of Alice's, and every write answers 404 (no existence leak).
	if items := bob.must(200, "GET", "/api/v1/sites", nil)["items"].([]any); len(items) != 0 {
		t.Fatalf("bob sees %v", items)
	}
	bob.must(404, "POST", "/api/v1/accounts/"+acc.ID.String()+"/sites", map[string]any{"domain": uniqueDomain(), "php_version": ""})
	bob.must(404, "GET", "/api/v1/sites/"+siteID, nil)
	bob.must(404, "PATCH", "/api/v1/sites/"+siteID, map[string]any{"doc_root": "x"})
	bob.must(404, "DELETE", "/api/v1/sites/"+siteID, map[string]any{"confirm": "x"})
	bob.must(404, "POST", "/api/v1/sites/"+siteID+"/domains", map[string]any{"name": uniqueDomain()})
	bob.must(404, "POST", "/api/v1/domains/"+domainID+"/primary", nil)
	bob.must(404, "POST", "/api/v1/domains/"+domainID+"/dns-check", nil)
	bob.must(404, "DELETE", "/api/v1/domains/"+domainID, nil)
	bob.must(404, "PATCH", "/api/v1/domains/"+domainID, map[string]any{"redirect_to_primary": true})
	bob.must(404, "POST", "/api/v1/domains/"+domainID+"/certificate", nil)
	bob.must(404, "DELETE", "/api/v1/domains/"+domainID+"/certificate", nil)
	certPEM, keyPEM := testCert(t, detail["domains"].([]any)[0].(map[string]any)["name"].(string), time.Now().Add(90*24*time.Hour))
	bob.must(404, "PUT", "/api/v1/domains/"+domainID+"/certificate", map[string]any{"certificate": certPEM, "private_key": keyPEM})

	// Alice sees her site in the list, filtered by account too.
	items := a.must(200, "GET", "/api/v1/sites?account_id="+acc.ID.String(), nil)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != siteID {
		t.Fatalf("alice's sites = %v", items)
	}
}

func TestSiteChangesRefusedWhileAccountIsDeleted(t *testing.T) {
	e := newEnv(t)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	if _, err := e.q.SetHostingAccountState(context.Background(), sqlc.SetHostingAccountStateParams{
		ID: acc.ID, Status: "error", DesiredStatus: "deleted",
	}); err != nil {
		t.Fatal(err)
	}
	b.must(409, "POST", "/api/v1/accounts/"+acc.ID.String()+"/sites", map[string]any{"domain": uniqueDomain(), "php_version": ""})
	got, err := e.q.GetHostingAccount(context.Background(), acc.ID)
	if err != nil || got.DesiredStatus != "deleted" || got.Status != "error" {
		t.Fatalf("account changed: %+v %v", got, err)
	}
}
