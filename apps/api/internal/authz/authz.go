// Package authz is the single place that decides who may do what.
// Handlers call Can; nothing else compares roles.
package authz

import (
	"github.com/google/uuid"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

// Roles.
const (
	RoleAdmin    = "admin"
	RoleReseller = "reseller"
	RoleUser     = "user"
)

// Action names an operation.
type Action string

// Phase 0 actions.
const (
	SelfRead          Action = "self.read"
	SelfWrite         Action = "self.write"
	SystemInfo        Action = "system.info"
	SystemDiagnostics Action = "system.diagnostics"
	JobRead           Action = "job.read"
)

// Phase 5 actions: panel users. The resource is the user acted on, so a
// reseller reaches only users whose parent they are; nobody reaches
// themselves this way (that is SelfRead and SelfWrite).
const (
	UserList  Action = "user.list" // what is listed depends on the caller
	UserRead  Action = "user.read"
	UserWrite Action = "user.write" // rename, invite again, sign-in on and off, reset 2FA, delete
	// UserInvite adds a customer; resellers may, for themselves.
	UserInvite Action = "user.invite"
	// UserAdmin sets roles and resellers.
	UserAdmin Action = "user.admin"
)

// Packages: the limits accounts are given.
const (
	PackageManage  Action = "package.manage"
	AccountPackage Action = "account.package"
	// HostingAdmin is hosting without an allowance: the server's packages,
	// resellers' allowances, and suspensions a reseller cannot lift.
	HostingAdmin  Action = "hosting.admin"
	AllowanceRead Action = "allowance.read" // the resource is the reseller
)

// Phase 1 actions: hosting accounts.
const (
	AccountCreate   Action = "account.create"
	AccountRead     Action = "account.read"
	AccountSuspend  Action = "account.suspend"
	AccountDelete   Action = "account.delete"
	SystemReconcile Action = "system.reconcile"
)

// Phase 1 actions: sites and domains inside a hosting account. The resource
// owner is the account's owner.
const (
	SiteCreate  Action = "site.create"
	SiteRead    Action = "site.read"
	SiteUpdate  Action = "site.update"
	SiteDelete  Action = "site.delete"
	DomainWrite Action = "domain.write" // add, remove, make primary, check DNS
	// The file manager works inside the account's home, as its Linux user.
	FilesRead  Action = "files.read"
	FilesWrite Action = "files.write"
	// Databases and database users in MariaDB, named <account>_<name>.
	DbRead  Action = "db.read"
	DbWrite Action = "db.write" // create, drop, grants, password resets
	// WordPress on a site: WP-CLI in the account's container.
	WpRead  Action = "wordpress.read"
	WpWrite Action = "wordpress.write" // install, check, update, cache

	// TerminalOpen opens a shell in the account's container (also needs a
	// step-up sign-in confirmation).
	TerminalOpen Action = "terminal.open"

	// Cron jobs run in the account's container, as its Linux user.
	CronRead  Action = "cron.read"
	CronWrite Action = "cron.write" // create, change, delete
	// DNS zones and their records, served by PowerDNS.
	DNSRead  Action = "dns.read"
	DNSWrite Action = "dns.write" // zones and records
	// Mail domains, mailboxes and aliases of a hosting account.
	MailRead  Action = "mail.read"
	MailWrite Action = "mail.write"
	// Backups of a hosting account: settings, back up now, browse, restore.
	BackupRead  Action = "backup.read"
	BackupWrite Action = "backup.write"
	// BackupAdmin sets where the server's backups go (admins).
	BackupAdmin Action = "backup.admin"
	// The security centre: checklist, firewall, sign-in activity (admins).
	SecurityRead  Action = "security.read"
	SecurityWrite Action = "security.write"
	// Malware scans of a hosting account and acting on what they found.
	MalwareRead  Action = "malware.read"
	MalwareWrite Action = "malware.write"

	// Stats: an account's or a site's usage; on the system resource, the
	// host's (admin only).
	StatsRead Action = "stats.read"

	// Apps (Phase 2): read; create, change and delete (and their domains);
	// deploy.
	AppRead   Action = "app.read"
	AppWrite  Action = "app.write"
	AppDeploy Action = "app.deploy"
)

// Resource identifies what an action targets. OwnerID is nil for
// system-wide resources.
type Resource struct {
	OwnerID *uuid.UUID
	// OwnerParentID is the owner's reseller (users.parent_id), when known.
	OwnerParentID *uuid.UUID
}

type rule struct {
	roles      map[string]bool // roles allowed regardless of ownership
	ownerMay   bool            // the resource owner may act
	resellerOn bool            // the owner's reseller may act
	// resellerOwn lets a reseller act on what is their own, where an
	// ordinary owner may not.
	resellerOwn bool
}

func roles(r ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range r {
		m[x] = true
	}
	return m
}

var policy = map[Action]rule{
	SelfRead:          {roles: roles(RoleAdmin, RoleReseller, RoleUser)},
	SelfWrite:         {roles: roles(RoleAdmin, RoleReseller, RoleUser)},
	SystemInfo:        {roles: roles(RoleAdmin)},
	SystemDiagnostics: {roles: roles(RoleAdmin)},
	JobRead:           {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},

	UserList:   {roles: roles(RoleAdmin, RoleReseller)},
	UserRead:   {roles: roles(RoleAdmin), resellerOn: true},
	UserWrite:  {roles: roles(RoleAdmin), resellerOn: true},
	UserInvite: {roles: roles(RoleAdmin, RoleReseller)},
	UserAdmin:  {roles: roles(RoleAdmin)},

	// Resellers manage packages of their own; the handlers keep them apart.
	PackageManage:  {roles: roles(RoleAdmin, RoleReseller)},
	AccountPackage: {roles: roles(RoleAdmin), resellerOn: true, resellerOwn: true},
	HostingAdmin:   {roles: roles(RoleAdmin)},
	AllowanceRead:  {roles: roles(RoleAdmin), resellerOwn: true},

	// Creating, suspending and deleting accounts uses server resources: for
	// admins, and for resellers within their allowance.
	AccountCreate:   {roles: roles(RoleAdmin, RoleReseller)},
	AccountRead:     {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	AccountSuspend:  {roles: roles(RoleAdmin), resellerOn: true, resellerOwn: true},
	AccountDelete:   {roles: roles(RoleAdmin), resellerOn: true, resellerOwn: true},
	SystemReconcile: {roles: roles(RoleAdmin)},

	// Inside an account its owner (and the owner's reseller) manage sites;
	// the account's limits cap what that costs (P1-D14).
	SiteCreate:    {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	SiteRead:      {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	SiteUpdate:    {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	SiteDelete:    {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	DomainWrite:   {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	FilesRead:     {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	FilesWrite:    {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	DbRead:        {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	DbWrite:       {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	WpRead:        {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	WpWrite:       {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	TerminalOpen:  {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	CronRead:      {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	CronWrite:     {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	DNSRead:       {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	DNSWrite:      {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	MailRead:      {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	MailWrite:     {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	BackupRead:    {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	BackupWrite:   {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	BackupAdmin:   {roles: roles(RoleAdmin)},
	SecurityRead:  {roles: roles(RoleAdmin)},
	SecurityWrite: {roles: roles(RoleAdmin)},
	MalwareRead:   {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	MalwareWrite:  {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	StatsRead:     {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	AppRead:       {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	AppWrite:      {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
	AppDeploy:     {roles: roles(RoleAdmin), ownerMay: true, resellerOn: true},
}

// Can reports whether p may perform action on res. Unknown actions, missing
// principals and non-active sessions are always denied.
func Can(p *reqctx.Principal, action Action, res Resource) bool {
	if p == nil || p.State != reqctx.StateActive {
		return false
	}
	r, ok := policy[action]
	if !ok {
		return false
	}
	if r.roles[p.Role] {
		return true
	}
	if res.OwnerID == nil {
		return false
	}
	if r.ownerMay && *res.OwnerID == p.UserID {
		return true
	}
	if r.resellerOwn && p.Role == RoleReseller && *res.OwnerID == p.UserID {
		return true
	}
	if r.resellerOn && p.Role == RoleReseller && res.OwnerParentID != nil && *res.OwnerParentID == p.UserID {
		return true
	}
	return false
}

// Actions returns every defined action (used by tests to prove full coverage).
func Actions() []Action {
	out := make([]Action, 0, len(policy))
	for a := range policy {
		out = append(out, a)
	}
	return out
}
