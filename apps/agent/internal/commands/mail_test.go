package commands

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/execsafe"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

const testMailHash = "$argon2id$v=19$m=19456,t=2,p=1$c29tZXNhbHRzb21lc2FsdA$RdescudvJCsgt3ub+b7dWRWJTmaaJObGRdescudvJCs"

func testDKIMKey(t *testing.T) string {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

type mailFake struct {
	calls []string
	out   string
	fail  string
}

func newMailService(t *testing.T) (*Service, *mailFake) {
	t.Helper()
	old := chownMail
	chownMail = func(*os.Root, string, int) error { return nil }
	oldStore := chownMailStore
	chownMailStore = func(*os.Root, string, int) error { return nil }
	t.Cleanup(func() { chownMail, chownMailStore = old, oldStore })
	f := &mailFake{}
	s := &Service{Accounts: DefaultAccounts}
	s.Mail = MailConfig{Dir: filepath.Join(t.TempDir(), "mail"), Root: t.TempDir(), GID: 5001, Run: func(_ context.Context, bin execsafe.Binary, args ...string) ([]byte, error) {
		c := filepath.Base(string(bin)) + " " + strings.Join(args, " ")
		f.calls = append(f.calls, c)
		if f.fail != "" && strings.HasPrefix(c, f.fail) {
			return nil, errors.New("down")
		}
		return []byte(f.out), nil
	}}
	return s, f
}

func mailRef(name string, n uint32) *agentv1.AccountRef {
	return &agentv1.AccountRef{Name: name, Uid: DefaultAccounts.UIDMin + n}
}

func box(local string, login bool) *agentv1.Mailbox {
	return &agentv1.Mailbox{Local: local, PasswordHash: testMailHash, QuotaMb: 500, Login: login}
}

func readMail(t *testing.T, s *Service, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.Mail.Dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMailApply(t *testing.T) {
	s, f := newMailService(t)
	apply := func(d ...*agentv1.MailDomain) (*agentv1.MailApplyResponse, error) {
		return s.MailApply(context.Background(), &agentv1.MailApplyRequest{Domains: d})
	}
	a := &agentv1.MailDomain{
		Account: mailRef("shop", 1), Name: "a.test", DkimSelector: "orbio", DkimPrivateKey: testDKIMKey(t),
		Mailboxes: []*agentv1.Mailbox{box("bob", false), box("ann", true)},
		Aliases: []*agentv1.MailAlias{
			{Local: "info", Destinations: []string{"ann@a.test", "eve@b.test", "out+x@ext.test"}},
			{Local: "*", Destinations: []string{"ann@a.test"}},
		},
	}
	b := &agentv1.MailDomain{Account: mailRef("other", 2), Name: "b.test", Mailboxes: []*agentv1.Mailbox{box("eve", true)}}
	r, err := apply(a, b)
	if err != nil || !r.GetChanged() {
		t.Fatalf("%v %v", r, err)
	}
	for name, want := range map[string]string{
		"postfix/domains":   "a.test OK\nb.test OK\n",
		"postfix/mailboxes": "ann@a.test OK\nbob@a.test OK\neve@b.test OK\n",
		// The mailboxes of a domain with a catch-all need a line of their own.
		"postfix/aliases": "@a.test ann@a.test\nann@a.test ann@a.test\nbob@a.test bob@a.test\ninfo@a.test ann@a.test,eve@b.test,out+x@ext.test\n",
		// eve is another account's: the alias does not let that mailbox send as info@.
		"postfix/senders":      "ann@a.test ann@a.test\nbob@a.test bob@a.test\neve@b.test eve@b.test\ninfo@a.test ann@a.test\n",
		"dovecot/passdb":       "ann@a.test:" + testMailHash + "\neve@b.test:" + testMailHash + "\n",
		"rspamd/selectors.map": "a.test orbio\n",
		"rspamd/keys.map":      "a.test /etc/orbiopanel/mail/rspamd/dkim/a.test.orbio.key\n",
	} {
		if got := readMail(t, s, name); got != want {
			t.Errorf("%s:\n%s\nwant:\n%s", name, got, want)
		}
	}
	if got := readMail(t, s, "dovecot/userdb"); !strings.Contains(got, "bob@a.test::20001:20001::/var/vmail/shop/a.test/bob::userdb_quota_rule=*:storage=500M\n") {
		t.Errorf("userdb:\n%s", got)
	}
	if readMail(t, s, "rspamd/senders.map") != readMail(t, s, "postfix/senders") {
		t.Error("Rspamd and Postfix disagree on who may send as what")
	}
	if !slices.Equal(f.calls, []string{"postfix reload", "rspamadm control reload"}) {
		t.Errorf("calls %v", f.calls)
	}

	// The same again, in another order: nothing is reloaded.
	f.calls = nil
	if r, err := apply(b, a); err != nil || r.GetChanged() || len(f.calls) != 0 {
		t.Fatalf("repeat: %v %v %v", r, err, f.calls)
	}

	// A failed reload is retried although the files are already right.
	f.fail = "postfix"
	a.Mailboxes[1].Login = false
	if _, err := apply(a, b); err == nil {
		t.Fatal("a failed reload was not reported")
	}
	if !slices.Contains(f.calls, "doveadm kick ann@a.test") {
		t.Errorf("a disabled mailbox keeps its sessions: %v", f.calls)
	}
	f.fail, f.calls = "", nil
	if _, err := apply(a, b); err != nil || len(f.calls) != 2 {
		t.Fatalf("retry: %v %v", err, f.calls)
	}

	// A removed domain: its sessions end; the key of a removed one goes.
	f.calls = nil
	if _, err := apply(a); err != nil || !slices.Contains(f.calls, "doveadm kick eve@b.test") {
		t.Errorf("%v, calls %v", err, f.calls)
	}
	if _, err := apply(); err != nil {
		t.Fatal(err)
	}
	if k, _ := os.ReadDir(filepath.Join(s.Mail.Dir, "rspamd/dkim")); len(k) != 0 {
		t.Errorf("keys left: %v", k)
	}
}

func TestMailApplyRefuses(t *testing.T) {
	s, _ := newMailService(t)
	key := testDKIMKey(t)
	ok := func() *agentv1.MailDomain {
		return &agentv1.MailDomain{
			Account: mailRef("shop", 1), Name: "a.test", DkimSelector: "orbio", DkimPrivateKey: key,
			Mailboxes: []*agentv1.Mailbox{box("ann", true)}, Aliases: []*agentv1.MailAlias{{Local: "info", Destinations: []string{"ann@a.test"}}},
		}
	}
	target := func(v ...string) func(d *agentv1.MailDomain) {
		return func(d *agentv1.MailDomain) { d.Aliases[0].Destinations = v }
	}
	local := func(v string) func(d *agentv1.MailDomain) {
		return func(d *agentv1.MailDomain) { d.Mailboxes[0].Local = v }
	}
	for name, change := range map[string]func(d *agentv1.MailDomain){
		"domain":           func(d *agentv1.MailDomain) { d.Name = "a.test OK\nevil.test" },
		"upper case":       func(d *agentv1.MailDomain) { d.Name = "A.test" },
		"single label":     func(d *agentv1.MailDomain) { d.Name = "localhost" },
		"account":          func(d *agentv1.MailDomain) { d.Account.Name = "../etc" },
		"local colon":      local("a:b"),
		"local dots":       local("a..b"),
		"local parent":     local(".."),
		"hash":             func(d *agentv1.MailDomain) { d.Mailboxes[0].PasswordHash = "{PLAIN}x" },
		"hash line":        func(d *agentv1.MailDomain) { d.Mailboxes[0].PasswordHash += "\nroot@a.test:" + testMailHash },
		"quota":            func(d *agentv1.MailDomain) { d.Mailboxes[0].QuotaMb = 0 },
		"twice":            func(d *agentv1.MailDomain) { d.Mailboxes = append(d.Mailboxes, box("ann", true)) },
		"alias twice":      func(d *agentv1.MailDomain) { d.Aliases = append(d.Aliases, d.Aliases[0]) },
		"no destination":   target(),
		"pipe":             target("|/bin/sh@a.test"),
		"include":          target(":include:/etc/passwd"),
		"file":             target("/etc/cron.d/x@a.test"),
		"two in one":       target("x@a.test,y@a.test"),
		"too many targets": target(slices.Repeat([]string{"x@a.test"}, 21)...),
		"key":              func(d *agentv1.MailDomain) { d.DkimPrivateKey = "x" },
		"key trailing":     func(d *agentv1.MailDomain) { d.DkimPrivateKey += "junk" },
		"selector":         func(d *agentv1.MailDomain) { d.DkimSelector = "../x" },
	} {
		d := ok()
		change(d)
		if _, err := s.MailApply(context.Background(), &agentv1.MailApplyRequest{Domains: []*agentv1.MailDomain{d}}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := s.MailApply(context.Background(), &agentv1.MailApplyRequest{Domains: []*agentv1.MailDomain{ok(), ok()}}); err == nil {
		t.Error("a domain twice was accepted")
	}
	s.Mail.Run = nil
	if _, err := s.MailApply(context.Background(), &agentv1.MailApplyRequest{}); !errors.Is(err, errMailOff) {
		t.Errorf("off: %v", err)
	}
}

func TestMailRemoveData(t *testing.T) {
	s, _ := newMailService(t)
	ctx := context.Background()
	var forgot []string
	s.Mail.Forget = func(_ context.Context, a []string) error { forgot = append(forgot, a...); return nil }
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "keep"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"shop/a.test/ann/Maildir", "shop/a.test/bob", "shop2/c.test/x"} {
		if err := os.MkdirAll(filepath.Join(s.Mail.Root, p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(s.Mail.Root, "shop/a.test/ann/Maildir/link")); err != nil {
		t.Fatal(err)
	}
	d := &agentv1.MailDomain{Account: mailRef("shop", 1), Name: "a.test", Mailboxes: []*agentv1.Mailbox{box("bob", true)}}
	if _, err := s.MailApply(ctx, &agentv1.MailApplyRequest{Domains: []*agentv1.MailDomain{d}}); err != nil {
		t.Fatal(err)
	}
	rm := func(domain, local string) (*agentv1.MailRemoveDataResponse, error) {
		return s.MailRemoveData(ctx, &agentv1.MailRemoveDataRequest{Account: mailRef("shop", 1), Domain: domain, Local: local})
	}
	for _, c := range [][2]string{{"a.test", "bob"}, {"a.test", ""}, {"", ""}} {
		if _, err := rm(c[0], c[1]); !errors.Is(err, errMailInUse) {
			t.Errorf("%v while in use: %v", c, err)
		}
	}
	for _, c := range [][2]string{{"..", ""}, {"a.test", ".."}, {"", "bob"}} {
		if _, err := rm(c[0], c[1]); !errors.Is(err, errInvalidMail) {
			t.Errorf("%v: %v", c, err)
		}
	}
	if r, err := rm("a.test", "ann"); err != nil || !r.GetRemoved() {
		t.Fatalf("%v %v", r, err)
	}
	if r, err := rm("a.test", "ann"); err != nil || r.GetRemoved() {
		t.Fatalf("again: %v %v", r, err)
	}
	// Another account's unproven claim to a.test ends: bob, who has a mailbox
	// there, keeps his webmail data.
	if _, err := s.MailRemoveData(ctx, &agentv1.MailRemoveDataRequest{Account: mailRef("shop2", 2), Domain: "a.test"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(forgot, []string{"ann@a.test", "ann@a.test"}) {
		t.Fatalf("webmail forgot %q", forgot)
	}
	if _, err := s.MailApply(ctx, &agentv1.MailApplyRequest{}); err != nil {
		t.Fatal(err)
	}
	if r, err := rm("", ""); err != nil || !r.GetRemoved() {
		t.Fatalf("account: %v %v", r, err)
	}
	if forgot[len(forgot)-1] != "@a.test" {
		t.Errorf("webmail forgot %q", forgot)
	}
	// A webmail that does not answer stops the deletion, so it is repeated.
	s.Mail.Forget = func(context.Context, []string) error { return errors.New("down") }
	if _, err := s.MailRemoveData(ctx, &agentv1.MailRemoveDataRequest{Account: mailRef("shop2", 2), Domain: "c.test"}); !errors.Is(err, errMailFailed) {
		t.Errorf("webmail down: %v", err)
	}
	for _, p := range []string{filepath.Join(s.Mail.Root, "shop2/c.test/x"), filepath.Join(outside, "keep")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s is gone: %v", p, err)
		}
	}
}

func TestMailUsage(t *testing.T) {
	s, f := newMailService(t)
	f.out = "Username\tQuota name\tType\tValue\tLimit\t%\nann@a.test\tUser quota\tSTORAGE\t10\t51200\t0\nann@a.test\tUser quota\tMESSAGE\t11\t-\t0\nbad user\tx\tSTORAGE\t1\t1\t0\n"
	r, err := s.MailUsage(context.Background(), &agentv1.MailUsageRequest{})
	if err != nil || len(r.GetMailboxes()) != 1 || r.GetMailboxes()[0].GetBytes() != 10240 || r.GetMailboxes()[0].GetMessages() != 11 {
		t.Fatalf("%v %v", r, err)
	}
}

func FuzzMailNames(f *testing.F) {
	for _, s := range []string{"ann", "a..b", "x@a.test", "|sh@a.test", "a b", "a\nb", "/x@a.test"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if validMailLocal(s) && (strings.ContainsAny(s, " \t\r\n:/,@|\"") || s == "." || s == "..") {
			t.Fatalf("local %q", s)
		}
		if validMailDomain(s) && (strings.ContainsAny(s, " \t\r\n:/,@|\"") || strings.Contains(s, "..")) {
			t.Fatalf("domain %q", s)
		}
		if validMailTarget(s) && (strings.ContainsAny(s, " \t\r\n:,|\"<>()\\") || strings.HasPrefix(s, "/")) {
			t.Fatalf("target %q", s)
		}
	})
}
