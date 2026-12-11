//go:build integration

package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/pdns"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/pdns/pdnstest"
)

// fakeMail keeps what the agent was last told. The agent's own tests check
// the lists it writes.
type fakeMail struct {
	agentv1.UnimplementedAgentServiceServer
	mu       sync.Mutex
	domains  map[string]*agentv1.MailDomain
	removed  []string
	usage    []*agentv1.MailboxUsage
	fail     bool
	restored []string
}

func (f *fakeMail) MailApply(_ context.Context, r *agentv1.MailApplyRequest) (*agentv1.MailApplyResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return nil, status.Error(codes.Internal, "mail_failed")
	}
	f.domains = map[string]*agentv1.MailDomain{}
	for _, d := range r.GetDomains() {
		f.domains[d.GetName()] = d
	}
	return &agentv1.MailApplyResponse{}, nil
}

func (f *fakeMail) MailRemoveData(_ context.Context, r *agentv1.MailRemoveDataRequest) (*agentv1.MailRemoveDataResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, r.GetAccount().GetName()+"/"+r.GetDomain()+"/"+r.GetLocal())
	return &agentv1.MailRemoveDataResponse{}, nil
}

func (f *fakeMail) MailUsage(context.Context, *agentv1.MailUsageRequest) (*agentv1.MailUsageResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &agentv1.MailUsageResponse{Mailboxes: f.usage}, nil
}

func (f *fakeMail) domain(name string) *agentv1.MailDomain {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.domains[name]
}

func (f *fakeMail) setFail(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = v
}

// fakeMailDNS is the public DNS.
type fakeMailDNS struct {
	mu  sync.Mutex
	mx  map[string]string
	txt map[string][]string
}

func (f *fakeMailDNS) LookupMX(_ context.Context, n string) ([]*net.MX, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if h, ok := f.mx[n]; ok {
		return []*net.MX{{Host: h, Pref: 10}}, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: n, IsNotFound: true}
}

func (f *fakeMailDNS) LookupTXT(_ context.Context, n string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasPrefix(n, "_dmarc.") {
		return nil, &net.DNSError{Err: "server misbehaving", Name: n, IsTemporary: true}
	}
	if t, ok := f.txt[n]; ok {
		return t, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: n, IsNotFound: true}
}

func mailEnv(t *testing.T, f *fakeMail) (*env, *fakeMailDNS) {
	t.Helper()
	t.Setenv("ORBIO_MAIL_HOSTNAME", "mail.panel.example")
	d := &fakeMailDNS{mx: map[string]string{}, txt: map[string][]string{}}
	testMailDNS = d
	t.Cleanup(func() { testMailDNS = nil })
	return newEnvWith(t, f), d
}

func TestMail(t *testing.T) {
	pd, url := pdnstest.Start(t)
	c, err := pdns.New(url, pdnstest.Key, []string{"ns1.panel.example"})
	must(t, err)
	testDNS = c
	t.Cleanup(func() { testDNS = nil })
	f := &fakeMail{}
	e, pub := mailEnv(t, f)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	base := "/api/v1/accounts/" + acc.ID.String()
	name := "m" + acc.Name + ".example"
	zone := b.must(201, "POST", base+"/dns/zones", map[string]any{"name": name, "defaults": false})["zone"].(map[string]any)["id"].(string)
	// The customer's own SPF record must survive.
	b.must(201, "POST", "/api/v1/dns/zones/"+zone+"/records", map[string]any{"name": "@", "type": "TXT", "content": "v=spf1 ip4:192.0.2.1 -all"})

	list := b.must(200, "GET", base+"/mail/domains", nil)
	if list["enabled"] != true || list["hostname"] != "mail.panel.example" {
		t.Fatalf("list %v", list)
	}
	d := b.must(201, "POST", base+"/mail/domains", map[string]any{"name": " " + strings.ToUpper(name) + "."})
	dom := d["domain"].(map[string]any)
	id := dom["id"].(string)
	if dom["name"] != name || dom["verified"] != false {
		t.Fatalf("domain %v", dom)
	}
	// Records were added to the zone, next to the customer's SPF.
	z := pd.Zone(name)
	if mx := z[name+"./MX"]; len(mx.Records) != 1 || mx.Records[0].Content != "10 mail.panel.example." {
		t.Fatalf("mx %v", mx)
	}
	if txt := z[name+"./TXT"]; len(txt.Records) != 1 || !strings.Contains(txt.Records[0].Content, "192.0.2.1") {
		t.Fatalf("spf was replaced: %v", txt)
	}
	dkim := z["orbio._domainkey."+name+"./TXT"]
	if len(dkim.Records) != 1 || z["_dmarc."+name+"./TXT"].Name == "" {
		t.Fatalf("dkim/dmarc missing: %v", z)
	}

	// A mailbox may be prepared, but the server takes no mail until the
	// domain is shown to be the customer's.
	boxes := "/api/v1/mail/domains/" + id + "/mailboxes"
	box := b.must(201, "POST", boxes, map[string]any{"local": "Ann", "password": "correct horse battery"})
	if box["address"] != "ann@"+name || box["quota_mb"] != float64(1024) || box["enabled"] != true {
		t.Fatalf("mailbox %v", box)
	}
	if f.domain(name) != nil {
		t.Fatal("an unverified domain reached the mail server")
	}
	verify := "/api/v1/mail/domains/" + id + "/verify"
	if _, r := b.do("POST", verify, nil); r["detail"] != "mail_not_verified" {
		t.Fatalf("verify without DNS: %v", r)
	}
	pub.mu.Lock()
	pub.txt[name] = []string{"v=spf1 ip4:192.0.2.1 -all", dom["verify_token"].(string)}
	pub.mu.Unlock()
	if v := b.must(200, "POST", verify, nil); v["verified"] != true {
		t.Fatalf("verify %v", v)
	}
	got := f.domain(name)
	if got == nil || got.GetAccount().GetName() != acc.Name || got.GetDkimSelector() != "orbio" || !strings.Contains(got.GetDkimPrivateKey(), "PRIVATE KEY") ||
		len(got.GetMailboxes()) != 1 || !got.GetMailboxes()[0].GetLogin() || !strings.HasPrefix(got.GetMailboxes()[0].GetPasswordHash(), "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("agent state %v", got.GetMailboxes())
	}

	// The DNS check: SPF without this server, DKIM and MX missing, DMARC unreadable.
	status := func() map[string]string {
		out := map[string]string{}
		for _, r := range b.must(200, "GET", "/api/v1/mail/domains/"+id+"/dns", nil)["records"].([]any) {
			m := r.(map[string]any)
			out[m["purpose"].(string)] = m["status"].(string)
		}
		return out
	}
	if s := status(); s["mx"] != "missing" || s["spf"] != "different" || s["dkim"] != "missing" || s["dmarc"] != "error" {
		t.Fatalf("dns status %v", s)
	}
	pub.mu.Lock()
	pub.mx[name] = "MAIL.panel.example."
	pub.txt[name] = []string{"v=spf1 mx -all"}
	pub.txt["orbio._domainkey."+name] = []string{strings.ReplaceAll(strings.Trim(dkim.Records[0].Content, `"`), `" "`, "")}
	pub.mu.Unlock()
	if s := status(); s["mx"] != "ok" || s["spf"] != "ok" || s["dkim"] != "ok" {
		t.Fatalf("dns status %v", s)
	}
	if r := b.must(200, "POST", "/api/v1/mail/domains/"+id+"/dns", nil); r["added"] != float64(0) {
		t.Fatalf("added twice: %v", r)
	}

	// Refusals.
	for want, q := range map[string][2]any{
		"mail_duplicate":          {boxes, map[string]any{"local": "ann", "password": "correct horse battery"}},
		"invalid_mail_local":      {boxes, map[string]any{"local": "a b", "password": "correct horse battery"}},
		"password_too_short":      {boxes, map[string]any{"local": "bob", "password": "short"}},
		"password_contains_email": {boxes, map[string]any{"local": "robert", "password": "robert@" + name}},
		"invalid_mail_target":     {"/api/v1/mail/domains/" + id + "/aliases", map[string]any{"local": "x", "destinations": []string{"|/bin/sh"}}},
		"dns_public_suffix":       {base + "/mail/domains", map[string]any{"name": "co.uk"}},
		"mail_domain_reserved":    {base + "/mail/domains", map[string]any{"name": "mail.panel.example"}},
		"domain_reserved":         {base + "/sites", map[string]any{"domain": "mail.panel.example", "php_version": ""}},
		"dns_zone_reserved":       {base + "/dns/zones", map[string]any{"name": "mail.panel.example"}},
	} {
		if _, r := b.do("POST", q[0].(string), q[1]); r["detail"] != want {
			t.Errorf("want %s: %v", want, r)
		}
	}

	// Aliases.
	al := b.must(201, "POST", "/api/v1/mail/domains/"+id+"/aliases", map[string]any{"local": "info", "destinations": []string{"Ann@" + name, "ann@" + name, "x@example.org"}})
	if len(al["destinations"].([]any)) != 2 || len(f.domain(name).GetAliases()) != 1 {
		t.Fatalf("alias %v", al)
	}
	b.must(200, "PUT", "/api/v1/mail/aliases/"+al["id"].(string), map[string]any{"destinations": []string{"y@example.org"}})
	if f.domain(name).GetAliases()[0].GetDestinations()[0] != "y@example.org" {
		t.Fatal("alias change did not reach the agent")
	}
	b.must(201, "POST", "/api/v1/mail/domains/"+id+"/aliases", map[string]any{"local": "*", "destinations": []string{"ann@" + name}})

	// Change a mailbox: no password keeps the hash.
	old := f.domain(name).GetMailboxes()[0].GetPasswordHash()
	one := "/api/v1/mail/mailboxes/" + box["id"].(string)
	b.must(200, "PUT", one, map[string]any{"quota_mb": 50, "enabled": false})
	if m := f.domain(name).GetMailboxes()[0]; m.GetLogin() || m.GetQuotaMb() != 50 || m.GetPasswordHash() != old {
		t.Fatalf("mailbox after update %v", m)
	}
	b.must(200, "PUT", one, map[string]any{"quota_mb": 50, "enabled": true, "password": "another long password"})
	if m := f.domain(name).GetMailboxes()[0]; !m.GetLogin() || m.GetPasswordHash() == old {
		t.Fatal("password not changed")
	}
	f.mu.Lock()
	f.usage = []*agentv1.MailboxUsage{{Address: "ann@" + name, Bytes: 2048, Messages: 3}}
	f.mu.Unlock()
	if m := b.must(200, "GET", "/api/v1/mail/domains/"+id, nil)["mailboxes"].([]any)[0].(map[string]any); m["used_bytes"] != float64(2048) || m["messages"] != float64(3) {
		t.Fatalf("usage %v", m)
	}

	// The mail server refusing: nothing is stored.
	f.setFail(true)
	if code, r := b.do("POST", boxes, map[string]any{"local": "carl", "password": "correct horse battery"}); code != 502 || r["detail"] != "mail_failed" {
		t.Fatalf("agent down: %d %v", code, r)
	}
	f.setFail(false)
	if n := len(b.must(200, "GET", "/api/v1/mail/domains/"+id, nil)["mailboxes"].([]any)); n != 1 {
		t.Fatalf("a refused mailbox was stored: %d", n)
	}

	// Another customer sees nothing, cannot take the name or one below the
	// zone, and their unverified claim of a free name blocks nobody.
	other, otherEmail := e.createUser(authz.RoleUser)
	oacc := e.createAccount(other.ID)
	ob := e.browser()
	ob.login(otherEmail)
	obase := "/api/v1/accounts/" + oacc.ID.String() + "/mail/domains"
	ob.must(404, "GET", base+"/mail/domains", nil)
	ob.must(404, "GET", "/api/v1/mail/domains/"+id, nil)
	ob.must(404, "PUT", one, map[string]any{"quota_mb": 50, "enabled": true})
	ob.must(404, "DELETE", "/api/v1/mail/aliases/"+al["id"].(string), nil)
	for _, n := range []string{name, "sub." + name} {
		if _, r := ob.do("POST", obase, map[string]any{"name": n}); r["detail"] != "mail_domain_taken" {
			t.Errorf("%s: %v", n, r)
		}
	}
	free := "f" + acc.Name + ".example"
	ob.must(201, "POST", obase, map[string]any{"name": free})
	mine := b.must(201, "POST", base+"/mail/domains", map[string]any{"name": free})["domain"].(map[string]any)
	pub.mu.Lock()
	pub.txt[free] = []string{mine["verify_token"].(string)}
	pub.mu.Unlock()
	b.must(200, "POST", "/api/v1/mail/domains/"+mine["id"].(string)+"/verify", nil)
	theirs := ob.must(200, "GET", obase, nil)["items"].([]any)[0].(map[string]any)
	pub.mu.Lock()
	pub.mx[free] = "mail.panel.example."
	pub.mu.Unlock()
	if _, r := ob.do("POST", "/api/v1/mail/domains/"+theirs["id"].(string)+"/verify", nil); r["detail"] != "mail_domain_taken" {
		t.Fatalf("second verify: %v", r)
	}

	// Suspending the account: mail still arrives, nobody signs in.
	if _, err := e.pool.Exec(context.Background(), "UPDATE hosting_accounts SET desired_status='suspended' WHERE id=$1", acc.ID); err != nil {
		t.Fatal(err)
	}
	if code, r := b.do("POST", boxes, map[string]any{"local": "dora", "password": "correct horse battery"}); code != 409 || r["detail"] != "account_suspended" {
		t.Fatalf("suspended: %v", r)
	}
	w := &jobs.Worker{Pool: e.pool, Q: e.q, Redis: e.rdb, Agent: startFakeAgent(t, f), Keys: e.keys, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	must(t, w.Mux().ProcessTask(context.Background(), asynq.NewTask(jobs.TypeMailSync, nil)))
	if g := f.domain(name); g == nil || g.GetMailboxes()[0].GetLogin() {
		t.Fatalf("suspended state %v", g)
	}
	if _, err := e.pool.Exec(context.Background(), "UPDATE hosting_accounts SET desired_status='active' WHERE id=$1", acc.ID); err != nil {
		t.Fatal(err)
	}

	// Deleting asks for a recent sign-in and removes the mail.
	e.expireReauth(b)
	if code, r := b.do("DELETE", one, nil); code != 403 || r["detail"] != "reauth_required" {
		t.Fatalf("delete without reauth: %d %v", code, r)
	}
	b.login(email)
	b.must(204, "DELETE", one, nil)
	b.must(204, "DELETE", "/api/v1/mail/domains/"+id, nil)
	if f.domain(name) != nil || len(f.removed) != 2 || f.removed[0] != acc.Name+"/"+name+"/ann" || f.removed[1] != acc.Name+"/"+name+"/" {
		t.Fatalf("after delete: %v", f.removed)
	}
	z = pd.Zone(name)
	if _, ok := z[name+"./MX"]; ok || len(z[name+"./TXT"].Records) != 1 || z["orbio._domainkey."+name+"./TXT"].Name != "" {
		t.Fatalf("records after delete %v", z)
	}
	for a, target := range map[string]string{
		"mail.domain.create": id, "mail.domain.verify": id, "mail.domain.delete": id,
		"mail.mailbox.create": box["id"].(string), "mail.mailbox.update": box["id"].(string), "mail.mailbox.delete": box["id"].(string),
		"mail.alias.create": al["id"].(string), "mail.alias.update": al["id"].(string), "mail.dns.add": zone, "mail.dns.remove": zone,
	} {
		if e.auditCount(a, target) < 1 {
			t.Errorf("audit %s missing", a)
		}
	}
	var leaked int
	must(t, e.pool.QueryRow(context.Background(), "SELECT count(*) FROM audit_log WHERE metadata::text LIKE '%argon2id%' OR metadata::text LIKE '%correct horse%'").Scan(&leaked))
	if leaked != 0 {
		t.Error("a mailbox password reached the audit log")
	}
}

// RestoreMailbox and SystemInfo: what the restore job needs of the agent.
func (f *fakeMail) RestoreMailbox(_ context.Context, r *agentv1.RestoreMailboxRequest) (*agentv1.RestoreMailboxResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restored = append(f.restored, r.GetLocal()+"@"+r.GetDomain()+" "+r.GetSnapshotId())
	return &agentv1.RestoreMailboxResponse{Folder: "Restored-0123abcd", Messages: 4}, nil
}

func (f *fakeMail) SystemInfo(context.Context, *agentv1.SystemInfoRequest) (*agentv1.SystemInfoResponse, error) {
	return &agentv1.SystemInfoResponse{Backups: true, Mail: true}, nil
}

func TestMailboxRestore(t *testing.T) {
	f := &fakeMail{}
	e, _ := mailEnv(t, f)
	ctx := context.Background()
	admin, email := e.createUser(authz.RoleAdmin)
	acc, other := e.createAccount(admin.ID), e.createAccount(admin.ID)
	b := e.browser()
	b.login(email)
	d := b.must(201, "POST", "/api/v1/accounts/"+acc.ID.String()+"/mail/domains", map[string]any{"name": "r" + acc.Name + ".example"})
	dom := d["domain"].(map[string]any)
	box := b.must(201, "POST", "/api/v1/mail/domains/"+dom["id"].(string)+"/mailboxes", map[string]any{"local": "ann", "password": "correct horse battery"})
	path := "/api/v1/mail/mailboxes/" + box["id"].(string) + "/restore"
	snap := map[string]sqlc.BackupSnapshot{}
	for _, a := range []sqlc.HostingAccount{acc, other} {
		if _, err := jobs.EnsureBackupSettings(ctx, e.q, e.keys, a.ID); err != nil {
			t.Fatal(err)
		}
		s, err := e.q.CreateBackupSnapshot(ctx, sqlc.CreateBackupSnapshotParams{AccountID: a.ID, SnapshotID: "0123abcd0123abcd", Databases: []string{}, Trigger: "manual", Destination: "local"})
		must(t, err)
		snap[a.Name] = s
	}
	// Another account's snapshot, even one this user may see, is refused.
	b.must(404, "POST", path, map[string]any{"snapshot_id": snap[other.Name].ID})
	job := b.must(202, "POST", path, map[string]any{"snapshot_id": snap[acc.Name].ID})["job"].(map[string]any)

	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := &jobs.Worker{Pool: e.pool, Q: e.q, Redis: e.rdb, Agent: startFakeAgent(t, f), Keys: e.keys, Audit: audit.New(e.pool, quiet), Log: quiet}
	raw, _ := json.Marshal(map[string]any{"job_id": job["id"], "account_id": acc.ID, "backup": map[string]any{"snapshot_id": snap[acc.Name].ID, "mailbox_id": box["id"]}})
	must(t, w.Mux().ProcessTask(ctx, asynq.NewTask(jobs.TypeBackupRestore, raw)))
	if len(f.restored) != 1 || f.restored[0] != box["address"].(string)+" 0123abcd0123abcd" {
		t.Fatalf("restored %v", f.restored)
	}
	if l := e.jobLog(job["id"].(string)); !strings.Contains(l, "Restored 4 message(s) of "+box["address"].(string)+" into the mail folder Restored-0123abcd") {
		t.Errorf("log %s", l)
	}
	man, err := jobs.BuildBackupManifest(ctx, e.q, acc, time.Now())
	if err != nil || !strings.Contains(string(man), `"name": "ann"`) || strings.Contains(string(man), "argon2") {
		t.Errorf("manifest %s %v", man, err)
	}
}

// An administrator's domain works at once; a server without a mail host
// name says so and refuses changes.
func TestMailAdminAndOff(t *testing.T) {
	f := &fakeMail{}
	e, _ := mailEnv(t, f)
	admin, email := e.createUser(authz.RoleAdmin)
	acc := e.createAccount(admin.ID)
	b := e.browser()
	b.login(email)
	base := "/api/v1/accounts/" + acc.ID.String() + "/mail/domains"
	name := "a" + acc.Name + ".example"
	if d := b.must(201, "POST", base, map[string]any{"name": name}); d["domain"].(map[string]any)["verified"] != true || f.domain(name) == nil {
		raw, _ := json.Marshal(d)
		t.Fatalf("admin domain %s", raw)
	}

	t.Setenv("ORBIO_MAIL_HOSTNAME", "")
	off := newEnvWith(t, f)
	ob := off.browser()
	ob.login(email)
	if l := ob.must(200, "GET", base, nil); l["enabled"] != false {
		t.Fatalf("off %v", l)
	}
	if code, r := ob.do("POST", base, map[string]any{"name": "b" + name}); code != 503 || r["detail"] != "mail_unavailable" {
		t.Fatalf("off create: %d %v", code, r)
	}
}
