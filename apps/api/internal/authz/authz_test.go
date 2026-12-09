package authz

import (
	"testing"

	"github.com/google/uuid"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

func TestPolicyMatrix(t *testing.T) {
	admin := &reqctx.Principal{UserID: uuid.New(), Role: RoleAdmin, State: reqctx.StateActive}
	reseller := &reqctx.Principal{UserID: uuid.New(), Role: RoleReseller, State: reqctx.StateActive}
	user := &reqctx.Principal{UserID: uuid.New(), Role: RoleUser, State: reqctx.StateActive}
	other := &reqctx.Principal{UserID: uuid.New(), Role: RoleUser, State: reqctx.StateActive}
	pendingAdmin := &reqctx.Principal{UserID: uuid.New(), Role: RoleAdmin, State: reqctx.StateMFAPending}

	userJob := Resource{OwnerID: &user.UserID, OwnerParentID: &reseller.UserID}
	orphanJob := Resource{OwnerID: &other.UserID}
	system := Resource{}

	cases := []struct {
		name string
		p    *reqctx.Principal
		a    Action
		r    Resource
		want bool
	}{
		{"nil principal", nil, SelfRead, system, false},
		{"mfa pending admin cannot do anything", pendingAdmin, SystemInfo, system, false},
		{"mfa pending cannot read self", pendingAdmin, SelfRead, system, false},
		{"unknown action denied", admin, Action("nope"), system, false},

		{"admin system info", admin, SystemInfo, system, true},
		{"reseller system info", reseller, SystemInfo, system, false},
		{"user system info", user, SystemInfo, system, false},
		{"admin diagnostics", admin, SystemDiagnostics, system, true},
		{"user diagnostics", user, SystemDiagnostics, system, false},

		{"owner reads own job", user, JobRead, userJob, true},
		{"other user cannot read job", other, JobRead, userJob, false},
		{"reseller reads child's job", reseller, JobRead, userJob, true},
		{"reseller cannot read non-child job", reseller, JobRead, orphanJob, false},
		{"admin reads any job", admin, JobRead, orphanJob, true},
		{"job without owner denied to user", user, JobRead, system, false},

		{"admin creates account", admin, AccountCreate, system, true},
		{"reseller cannot create account", reseller, AccountCreate, system, false},
		{"user cannot create account", user, AccountCreate, system, false},
		{"owner reads own account", user, AccountRead, userJob, true},
		{"other user cannot read account", other, AccountRead, userJob, false},
		{"reseller reads child's account", reseller, AccountRead, userJob, true},
		{"reseller cannot read non-child account", reseller, AccountRead, orphanJob, false},
		{"admin reads any account", admin, AccountRead, orphanJob, true},
		{"owner cannot suspend own account", user, AccountSuspend, userJob, false},
		{"reseller cannot suspend child's account", reseller, AccountSuspend, userJob, false},
		{"admin suspends account", admin, AccountSuspend, userJob, true},
		{"owner cannot delete own account", user, AccountDelete, userJob, false},
		{"reseller cannot delete child's account", reseller, AccountDelete, userJob, false},
		{"admin deletes account", admin, AccountDelete, userJob, true},
		{"admin reconcile", admin, SystemReconcile, system, true},
		{"user reconcile", user, SystemReconcile, system, false},

		{"user self read", user, SelfRead, system, true},
		{"user self write", user, SelfWrite, system, true},
	}
	for _, c := range cases {
		if got := Can(c.p, c.a, c.r); got != c.want {
			t.Errorf("%s: Can = %v, want %v", c.name, got, c.want)
		}
	}
}

// Every action must deny an inactive session and a nil principal.
func TestEveryActionDeniesUnauthenticated(t *testing.T) {
	pending := &reqctx.Principal{UserID: uuid.New(), Role: RoleAdmin, State: reqctx.StateMFAPending}
	for _, a := range Actions() {
		id := pending.UserID
		if Can(nil, a, Resource{OwnerID: &id}) || Can(pending, a, Resource{OwnerID: &id}) {
			t.Errorf("action %s allowed without an active session", a)
		}
	}
}
