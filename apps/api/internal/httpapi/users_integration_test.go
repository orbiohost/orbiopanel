//go:build integration

package httpapi

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/auth"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

func newUserEmail() string { return "it-" + uuid.NewString()[:13] + "@example.com" }

func (b *browser) refused(want, method, path string, body any) {
	b.e.t.Helper()
	if _, r := b.do(method, path, body); r["detail"] != want {
		b.e.t.Errorf("%s %s: want %s, got %v", method, path, want, r)
	}
}

func TestAdminManagesUsers(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, adminEmail := e.createUser(authz.RoleAdmin)
	a := e.browser()
	a.login(adminEmail)

	email := newUserEmail()
	u := a.must(201, "POST", "/api/v1/users", map[string]any{"email": email, "name": "Asha", "locale": "hi"})
	id := u["id"].(string)
	path := "/api/v1/users/" + id
	if u["status"] != "invited" || u["role"] != "user" {
		t.Fatalf("new user %v", u)
	}
	row := func() map[string]any {
		t.Helper()
		for _, x := range a.must(200, "GET", "/api/v1/users", nil)["items"].([]any) {
			if m := x.(map[string]any); m["id"] == id {
				return m
			}
		}
		t.Fatal("user is not listed")
		return nil
	}
	if r := row(); r["last_login"] != nil || r["two_factor"] != false || r["accounts"] != float64(0) {
		t.Fatalf("listed as %v", r)
	}
	a.refused("email_taken", "POST", "/api/v1/users", map[string]any{"email": strings.ToUpper(email), "name": "Again"})
	a.refused("invalid_role", "POST", "/api/v1/users", map[string]any{"email": newUserEmail(), "name": "X", "role": "root"})
	a.refused("invalid_email", "POST", "/api/v1/users", map[string]any{"email": "nobody", "name": "X"})
	a.refused("reseller_invalid", "POST", "/api/v1/users", map[string]any{"email": newUserEmail(), "name": "X", "reseller_id": admin.ID.String()})
	a.must(200, "POST", path+"/invite", nil)

	// They choose a password (the email itself is checked end to end).
	h, err := auth.NewHasher(1).Hash(ctx, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	uid := uuid.MustParse(id)
	if err := e.q.SetUserPassword(ctx, sqlc.SetUserPasswordParams{ID: uid, PasswordHash: &h}); err != nil {
		t.Fatal(err)
	}
	a.refused("user_not_invited", "POST", path+"/invite", nil)
	b := e.browser()
	b.login(email)
	if r := row(); r["status"] != "active" || r["last_login"] == nil {
		t.Fatalf("after sign-in %v", r)
	}
	// A customer manages nobody.
	b.must(403, "GET", "/api/v1/users", nil)
	b.must(403, "POST", "/api/v1/users", map[string]any{"email": newUserEmail(), "name": "X"})
	b.must(404, "POST", "/api/v1/users/"+admin.ID.String()+"/disable", nil)
	b.must(404, "PATCH", path, map[string]any{"name": "Me", "role": "admin"})

	// Off: signed out at once, and not let in. On: back.
	a.must(200, "POST", path+"/disable", nil)
	b.must(401, "GET", "/api/v1/me", nil)
	if code, _ := e.browser().do("POST", "/api/v1/auth/login", map[string]string{"email": email, "password": testPassword}); code == 200 {
		t.Fatal("a disabled user signed in")
	}
	a.must(200, "POST", path+"/enable", nil)
	b = e.browser()
	b.login(email)

	// A new role ends the sessions that had the old one.
	if r := a.must(200, "PATCH", path, map[string]any{"name": "Asha R", "role": "reseller"}); r["role"] != "reseller" || r["name"] != "Asha R" {
		t.Fatalf("role change %v", r)
	}
	b.must(401, "GET", "/api/v1/me", nil)

	// Lost phone: the second factor goes.
	if _, err := e.pool.Exec(ctx, "INSERT INTO user_totp (user_id, secret_enc, confirmed_at) VALUES ($1, 'x', now())", uid); err != nil {
		t.Fatal(err)
	}
	if row()["two_factor"] != true {
		t.Fatal("two_factor not shown")
	}
	a.must(200, "POST", path+"/reset-2fa", nil)
	if row()["two_factor"] != false {
		t.Fatal("two_factor still set")
	}

	// Not oneself, and not without confirming who one is.
	self := "/api/v1/users/" + admin.ID.String()
	for _, p := range []string{self + "/disable", self + "/reset-2fa"} {
		a.refused("user_is_self", "POST", p, nil)
	}
	a.refused("user_is_self", "DELETE", self, map[string]any{"confirm": adminEmail})
	e.expireReauth(a)
	a.refused("reauth_required", "POST", path+"/disable", nil)
	a.refused("reauth_required", "POST", "/api/v1/users", map[string]any{"email": newUserEmail(), "name": "X"})
	a.refused("reauth_required", "DELETE", path, map[string]any{"confirm": email})
	a = e.browser()
	a.login(adminEmail)

	// Deleting waits until nothing depends on the user.
	a.refused("confirm_mismatch", "DELETE", path, map[string]any{"confirm": "x"})
	child := a.must(201, "POST", "/api/v1/users", map[string]any{"email": newUserEmail(), "name": "Child", "reseller_id": id})
	a.refused("user_has_users", "DELETE", path, map[string]any{"confirm": email})
	a.refused("user_has_users", "PATCH", path, map[string]any{"name": "Asha", "role": "user"})
	childPath := "/api/v1/users/" + child["id"].(string)
	acc, err := e.q.CreateHostingAccount(ctx, sqlc.CreateHostingAccountParams{OwnerID: uuid.MustParse(child["id"].(string)), Name: "u" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]})
	if err != nil {
		t.Fatal(err)
	}
	a.refused("user_has_accounts", "DELETE", childPath, map[string]any{"confirm": child["email"]})
	if err := e.q.DeleteHostingAccount(ctx, acc.ID); err != nil {
		t.Fatal(err)
	}
	a.must(204, "DELETE", childPath, map[string]any{"confirm": child["email"]})
	a.must(204, "DELETE", path, map[string]any{"confirm": strings.ToUpper(email)})
	a.must(404, "POST", path+"/enable", nil)
	var n int
	if err := e.pool.QueryRow(ctx, "SELECT count(DISTINCT action) FROM audit_log WHERE target_id = $1 AND result = 'success' AND action LIKE 'user.%'", id).Scan(&n); err != nil || n != 7 {
		t.Errorf("%d kinds of change audited, want 7: %v", n, err)
	}
}

func TestResellerManagesOwnCustomers(t *testing.T) {
	e := newEnv(t)
	_, r1Email := e.createUser(authz.RoleReseller)
	r2, r2Email := e.createUser(authz.RoleReseller)
	admin, _ := e.createUser(authz.RoleAdmin)
	one, two := e.browser(), e.browser()
	one.login(r1Email)
	two.login(r2Email)

	c := one.must(201, "POST", "/api/v1/users", map[string]any{"email": newUserEmail(), "name": "Customer"})
	path := "/api/v1/users/" + c["id"].(string)
	if n := len(one.must(200, "GET", "/api/v1/users", nil)["items"].([]any)); n != 1 {
		t.Errorf("reseller sees %d users", n)
	}
	if n := len(two.must(200, "GET", "/api/v1/users", nil)["items"].([]any)); n != 0 {
		t.Errorf("another reseller sees %d users", n)
	}
	// Only customers, only their own.
	for _, role := range []string{"admin", "reseller"} {
		one.must(403, "POST", "/api/v1/users", map[string]any{"email": newUserEmail(), "name": "X", "role": role})
	}
	one.must(403, "POST", "/api/v1/users", map[string]any{"email": newUserEmail(), "name": "X", "reseller_id": r2.ID.String()})
	one.must(403, "PATCH", path, map[string]any{"name": "X", "role": "admin"})
	one.must(403, "PATCH", path, map[string]any{"name": "X", "reseller_id": r2.ID.String()})
	one.must(200, "PATCH", path, map[string]any{"name": "Customer One"})
	for _, p := range []string{path, "/api/v1/users/" + admin.ID.String()} {
		two.must(404, "PATCH", p, map[string]any{"name": "X"})
		two.must(404, "DELETE", p, map[string]any{"confirm": "x"})
		for _, act := range []string{"disable", "enable", "invite", "reset-2fa"} {
			two.must(404, "POST", p+"/"+act, nil)
		}
	}
	one.must(204, "DELETE", path, map[string]any{"confirm": c["email"]})
}

// The last admin who can sign in stays. In a transaction that is rolled back:
// the other admins in the shared test database are never really changed.
func TestLastAdminStays(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	last, _ := e.createUser(authz.RoleAdmin)
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := e.q.WithTx(tx)
	if err := keepAnAdmin(ctx, q, sqlc.User{ID: uuid.New(), Role: authz.RoleAdmin}); err != nil {
		t.Errorf("with others left: %v", err)
	}
	if _, err := tx.Exec(ctx, "UPDATE users SET role = 'user' WHERE role = 'admin' AND id <> $1", last.ID); err != nil {
		t.Fatal(err)
	}
	if err := keepAnAdmin(ctx, q, last); err == nil || err.Error() != "last_admin" {
		t.Errorf("last admin: %v", err)
	}
	if err := keepAnAdmin(ctx, q, sqlc.User{ID: last.ID, Role: authz.RoleUser}); err != nil {
		t.Errorf("a customer: %v", err)
	}
}
