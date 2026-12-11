//go:build integration

package httpapi

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
)

func TestResellerHostsWithinAllowance(t *testing.T) {
	e := newEnvWith(t, &fakeLimits{disk: map[string]uint64{}, memory: map[string]uint32{}})
	ctx := context.Background()
	_, adminEmail := e.createUser(authz.RoleAdmin)
	res, resEmail := e.createUser(authz.RoleReseller)
	rival, rivalEmail := e.createUser(authz.RoleReseller)
	cust, custEmail := e.createUser(authz.RoleUser)
	stranger, strangerEmail := e.createUser(authz.RoleUser)
	if _, err := e.q.UpdateUser(ctx, sqlc.UpdateUserParams{ID: cust.ID, Name: cust.Name, Role: cust.Role, ParentID: &res.ID}); err != nil {
		t.Fatal(err)
	}
	// Accounts go before the users that createUser removes at the end.
	t.Cleanup(func() {
		for _, q := range []string{
			"DELETE FROM hosting_accounts WHERE owner_id = ANY($1)",
			"DELETE FROM packages WHERE owner_id = ANY($1)",
			"UPDATE users SET parent_id = NULL WHERE id = ANY($1)",
		} {
			_, _ = e.pool.Exec(ctx, q, []uuid.UUID{res.ID, rival.ID, cust.ID, stranger.ID})
		}
	})
	login := func(email string) *browser {
		b := e.browser()
		b.login(email)
		return b
	}
	a, r, v, c := login(adminEmail), login(resEmail), login(rivalEmail), login(custEmail)
	refused := func(b *browser, want, method, path string, body any) {
		t.Helper()
		if code, x := b.do(method, path, body); x["detail"] != want {
			t.Fatalf("%s %s = %d %v, want %s", method, path, code, x, want)
		}
	}
	type m = map[string]any
	newName := func() string { return "t" + uuid.NewString()[:8] }
	allowance := "/api/v1/users/" + res.ID.String() + "/allowance"

	// Packages are a reseller's own: the same name twice, and unseen by others.
	starter := m{"name": "Starter", "limits": m{"disk_mb": 500, "sites": 2, "databases": 1, "mailboxes": 5, "apps": 0}}
	pkg := r.must(201, "POST", "/api/v1/packages", starter)["id"].(string)
	foreign := v.must(201, "POST", "/api/v1/packages", starter)["id"].(string)
	if l := r.must(200, "GET", "/api/v1/packages", nil)["items"].([]any); len(l) != 1 {
		t.Fatalf("reseller sees %v", l)
	}
	for _, x := range a.must(200, "GET", "/api/v1/packages", nil)["items"].([]any) {
		if id := x.(m)["id"]; id == pkg || id == foreign {
			t.Fatal("a reseller's package among the server's")
		}
	}
	r.must(404, "PUT", "/api/v1/packages/"+foreign, starter)
	r.must(404, "DELETE", "/api/v1/packages/"+foreign, nil)

	// Nothing without an allowance, which only an administrator gives.
	create := func(owner, pkg string) m { return m{"name": newName(), "owner_email": owner, "package_id": pkg} }
	refused(r, "allowance_accounts", "POST", "/api/v1/accounts", create(custEmail, pkg))
	r.must(404, "PUT", allowance, m{"accounts": 100})
	v.must(404, "GET", allowance, nil)
	c.must(404, "GET", "/api/v1/users/"+cust.ID.String()+"/allowance", nil)
	a.must(404, "PUT", "/api/v1/users/"+cust.ID.String()+"/allowance", m{"accounts": 1})
	a.must(200, "PUT", allowance, m{"accounts": 3, "disk_mb": 1000, "memory_mb": 1024})

	// Only for themselves and their customers, only with their own packages.
	refused(r, "owner_not_found", "POST", "/api/v1/accounts", create(strangerEmail, pkg))
	refused(r, "owner_not_found", "POST", "/api/v1/accounts", create(adminEmail, pkg))
	refused(r, "package_required", "POST", "/api/v1/accounts", create(custEmail, ""))
	refused(r, "package_not_found", "POST", "/api/v1/accounts", create(custEmail, foreign))
	c.must(403, "POST", "/api/v1/accounts", create(custEmail, pkg))
	made := r.must(202, "POST", "/api/v1/accounts", create(custEmail, pkg))["account"].(m)
	own := r.must(202, "POST", "/api/v1/accounts", create(resEmail, pkg))["account"].(m)
	refused(r, "allowance_disk", "POST", "/api/v1/accounts", create(custEmail, pkg))
	if g := r.must(200, "GET", allowance, nil)["given"].(m); g["accounts"] != 2.0 || g["disk_mb"] != 1000.0 || g["sites"] != 4.0 {
		t.Fatalf("given %v", g)
	}
	id, ownID := uuid.MustParse(made["id"].(string)), uuid.MustParse(own["id"].(string))
	e.finishJob(id)
	e.finishJob(ownID)
	base := "/api/v1/accounts/" + id.String()

	// Nor by a larger package, or by giving an account a larger one.
	refused(r, "allowance_disk", "PUT", "/api/v1/packages/"+pkg, m{"name": "Starter", "limits": m{"disk_mb": 501}})
	refused(r, "allowance_disk", "PUT", "/api/v1/packages/"+pkg, m{"name": "Starter", "limits": m{}})
	big := r.must(201, "POST", "/api/v1/packages", m{"name": "Big", "limits": m{"disk_mb": 800}})["id"].(string)
	heavy := r.must(201, "POST", "/api/v1/packages", m{"name": "Heavy", "limits": m{"disk_mb": 100, "memory_mb": 2048}})["id"].(string)
	refused(r, "allowance_disk", "PUT", base+"/package", m{"package_id": big})
	refused(r, "allowance_memory", "PUT", base+"/package", m{"package_id": heavy})
	refused(r, "package_required", "PUT", base+"/package", m{"package_id": ""})
	// With a smaller allowance, less is still possible.
	a.must(200, "PUT", allowance, m{"accounts": 1, "disk_mb": 100})
	r.must(200, "PUT", "/api/v1/packages/"+pkg, m{"name": "Starter", "limits": m{"disk_mb": 400, "sites": 2}})
	refused(r, "allowance_disk", "PUT", "/api/v1/packages/"+pkg, m{"name": "Starter", "limits": m{"disk_mb": 450, "sites": 2}})

	_ = e.lim.Reset(ctx, ratelimit.ExpensivePerUsr, res.ID.String())
	// A reseller suspends and resumes; not what an administrator suspended.
	v.must(404, "POST", base+"/suspend", nil)
	c.must(403, "POST", base+"/suspend", nil)
	r.must(202, "POST", base+"/suspend", nil)
	suspended := func() {
		t.Helper()
		if _, err := e.q.SetHostingAccountState(ctx, sqlc.SetHostingAccountStateParams{ID: id, Status: jobs.AccountSuspended, DesiredStatus: jobs.DesireSuspended}); err != nil {
			t.Fatal(err)
		}
	}
	suspended()
	r.must(202, "POST", base+"/resume", nil)
	suspended()
	if x := a.must(202, "POST", base+"/suspend", nil)["account"].(m); x["held"] != true {
		t.Fatalf("not held: %v", x)
	}
	suspended()
	refused(r, "account_held", "POST", base+"/resume", nil)
	refused(r, "account_held", "PUT", base+"/package", m{"package_id": pkg})
	refused(r, "account_held", "DELETE", base, m{"confirm": made["name"]})
	a.must(202, "POST", base+"/resume", nil)
	e.finishJob(id)
	r.must(202, "POST", base+"/suspend", nil)
	e.finishJob(id)
	e.expireReauth(r)
	refused(r, "reauth_required", "DELETE", "/api/v1/accounts/"+ownID.String(), m{"confirm": own["name"]})
	r = login(resEmail)
	r.must(202, "DELETE", "/api/v1/accounts/"+ownID.String(), m{"confirm": own["name"]})

	// A customer who leaves keeps the limits, not the reseller's package.
	a.must(200, "PATCH", "/api/v1/users/"+cust.ID.String(), m{"name": "Moved", "reseller_id": rival.ID.String()})
	r.must(404, "GET", base, nil)
	if x := v.must(200, "GET", base, nil); x["package_id"] != nil || x["own_limits"] != true {
		t.Fatalf("after the move %v", x)
	}
	if u := c.must(200, "GET", base+"/usage", nil); u["sites"].(m)["limit"] != 2.0 {
		t.Fatalf("limits lost: %v", u)
	}

	// No longer a reseller: packages and allowance are gone, accounts stay.
	a.must(200, "PATCH", "/api/v1/users/"+res.ID.String(), m{"name": "Former", "role": "user"})
	if got, err := e.q.GetUserByID(ctx, res.ID); err != nil || got.ResellerLimits != nil {
		t.Fatalf("allowance %s %v", got.ResellerLimits, err)
	}
	var left int
	if err := e.pool.QueryRow(ctx, "SELECT count(*) FROM packages WHERE owner_id = $1", res.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d packages left %v", left, err)
	}
	if got, err := e.q.GetHostingAccount(ctx, ownID); err != nil || got.PackageID != nil {
		t.Fatalf("own account %v %v", got.PackageID, err)
	}
}

// Two requests at once do not both get the last place.
func TestAllowanceHoldsUnderConcurrency(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	res, email := e.createUser(authz.RoleReseller)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(ctx, "DELETE FROM hosting_accounts WHERE owner_id = $1", res.ID)
		_, _ = e.pool.Exec(ctx, "DELETE FROM packages WHERE owner_id = $1", res.ID)
	})
	if _, err := e.q.SetResellerLimits(ctx, sqlc.SetResellerLimitsParams{ID: res.ID, ResellerLimits: []byte(`{"accounts":1}`)}); err != nil {
		t.Fatal(err)
	}
	b := e.browser()
	b.login(email)
	pkg := b.must(201, "POST", "/api/v1/packages", map[string]any{"name": "P", "limits": map[string]any{}})["id"].(string)
	codes := make(chan int, 4)
	for range cap(codes) {
		x := e.browser()
		x.login(email)
		go func() {
			code, _ := x.do("POST", "/api/v1/accounts", map[string]any{"name": "t" + uuid.NewString()[:8], "package_id": pkg})
			codes <- code
		}()
	}
	made := 0
	for range cap(codes) {
		if <-codes == 202 {
			made++
		}
	}
	if made != 1 {
		t.Fatalf("%d accounts made, want 1", made)
	}
}
