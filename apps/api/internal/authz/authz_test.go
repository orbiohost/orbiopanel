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

		{"owner creates site in own account", user, SiteCreate, userJob, true},
		{"other user cannot create site", other, SiteCreate, userJob, false},
		{"reseller creates site for child", reseller, SiteCreate, userJob, true},
		{"reseller cannot create site for non-child", reseller, SiteCreate, orphanJob, false},
		{"admin creates site anywhere", admin, SiteCreate, orphanJob, true},
		{"site create needs an account", user, SiteCreate, system, false},
		{"owner reads own site", user, SiteRead, userJob, true},
		{"other user cannot read site", other, SiteRead, userJob, false},
		{"owner updates own site", user, SiteUpdate, userJob, true},
		{"other user cannot update site", other, SiteUpdate, userJob, false},
		{"owner deletes own site", user, SiteDelete, userJob, true},
		{"other user cannot delete site", other, SiteDelete, userJob, false},
		{"owner reads own files", user, FilesRead, userJob, true},
		{"owner changes own files", user, FilesWrite, userJob, true},
		{"other user cannot read files", other, FilesRead, userJob, false},
		{"other user cannot change files", other, FilesWrite, userJob, false},
		{"reseller changes child's files", reseller, FilesWrite, userJob, true},
		{"reseller cannot change non-child's files", reseller, FilesWrite, orphanJob, false},
		{"admin changes any files", admin, FilesWrite, orphanJob, true},
		{"files need an account", user, FilesRead, system, false},
		{"reseller cannot delete non-child site", reseller, SiteDelete, orphanJob, false},
		{"owner edits own domains", user, DomainWrite, userJob, true},
		{"other user cannot edit domains", other, DomainWrite, userJob, false},
		{"admin edits any domains", admin, DomainWrite, orphanJob, true},
		{"owner reads own databases", user, DbRead, userJob, true},
		{"owner changes own databases", user, DbWrite, userJob, true},
		{"other user cannot read databases", other, DbRead, userJob, false},
		{"other user cannot change databases", other, DbWrite, userJob, false},
		{"reseller changes child's databases", reseller, DbWrite, userJob, true},
		{"reseller cannot read non-child's databases", reseller, DbRead, orphanJob, false},
		{"reseller cannot change non-child's databases", reseller, DbWrite, orphanJob, false},
		{"owner manages own WordPress", user, WpWrite, userJob, true},
		{"other user cannot read WordPress", other, WpRead, userJob, false},
		{"other user cannot change WordPress", other, WpWrite, userJob, false},
		{"reseller manages child's WordPress", reseller, WpWrite, userJob, true},
		{"reseller cannot change non-child's WordPress", reseller, WpWrite, orphanJob, false},
		{"admin changes any databases", admin, DbWrite, orphanJob, true},
		{"databases need an account", user, DbRead, system, false},
		{"database changes need an account", user, DbWrite, system, false},
		{"owner opens a terminal in own account", user, TerminalOpen, userJob, true},
		{"other user cannot open a terminal", other, TerminalOpen, userJob, false},
		{"reseller opens a terminal in child's account", reseller, TerminalOpen, userJob, true},
		{"reseller cannot open a terminal in non-child's account", reseller, TerminalOpen, orphanJob, false},
		{"admin opens a terminal in any account", admin, TerminalOpen, orphanJob, true},
		{"terminals need an account", user, TerminalOpen, system, false},
		{"owner reads cron jobs in own account", user, CronRead, userJob, true},
		{"owner changes cron jobs in own account", user, CronWrite, userJob, true},
		{"other user cannot read cron jobs", other, CronRead, userJob, false},
		{"other user cannot change cron jobs", other, CronWrite, userJob, false},
		{"owner changes DNS in own account", user, DNSWrite, userJob, true},
		{"owner changes mail in own account", user, MailWrite, userJob, true},
		{"other user cannot read mail", other, MailRead, userJob, false},
		{"other user cannot read DNS", other, DNSRead, userJob, false},
		{"reseller changes DNS in child's account", reseller, DNSWrite, userJob, true},
		{"reseller changes cron jobs in child's account", reseller, CronWrite, userJob, true},
		{"reseller cannot change cron jobs in non-child's account", reseller, CronWrite, orphanJob, false},
		{"admin changes cron jobs in any account", admin, CronWrite, orphanJob, true},
		{"cron jobs need an account", user, CronWrite, system, false},
		{"owner reads own account stats", user, StatsRead, userJob, true},
		{"other user cannot read stats", other, StatsRead, userJob, false},
		{"reseller reads child's stats", reseller, StatsRead, userJob, true},
		{"reseller cannot read non-child stats", reseller, StatsRead, orphanJob, false},
		{"only admin reads host stats", user, StatsRead, system, false},
		{"reseller cannot read host stats", reseller, StatsRead, system, false},
		{"admin reads host stats", admin, StatsRead, system, true},
		{"owner reads apps in own account", user, AppRead, userJob, true},
		{"owner changes apps in own account", user, AppWrite, userJob, true},
		{"other user cannot read apps", other, AppRead, userJob, false},
		{"other user cannot change apps", other, AppWrite, userJob, false},
		{"reseller changes apps in child's account", reseller, AppWrite, userJob, true},
		{"owner deploys apps in own account", user, AppDeploy, userJob, true},
		{"other user cannot deploy apps", other, AppDeploy, userJob, false},
		{"reseller cannot change apps in non-child's account", reseller, AppWrite, orphanJob, false},
		{"admin changes apps in any account", admin, AppWrite, orphanJob, true},
		{"apps need an account", user, AppWrite, system, false},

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
