//go:build integration

package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// fakeShell echoes input back as "echo:<input>" and exits on "exit\n".
type fakeShell struct {
	agentv1.UnimplementedAgentServiceServer
	mu      sync.Mutex
	opens   []*agentv1.ShellOpen
	resizes [][2]uint32
	fail    error
}

func (f *fakeShell) OpenShell(st grpc.BidiStreamingServer[agentv1.OpenShellRequest, agentv1.OpenShellResponse]) error {
	first, err := st.Recv()
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.opens = append(f.opens, first.GetOpen())
	fail := f.fail
	f.mu.Unlock()
	if fail != nil {
		return fail
	}
	if err := st.Send(&agentv1.OpenShellResponse{Msg: &agentv1.OpenShellResponse_Started{Started: true}}); err != nil {
		return err
	}
	for {
		m, err := st.Recv()
		if err != nil {
			return nil //nolint:nilerr // the client closing ends the shell
		}
		switch x := m.GetMsg().(type) {
		case *agentv1.OpenShellRequest_Data:
			if string(x.Data) == "exit\n" {
				return st.Send(&agentv1.OpenShellResponse{Msg: &agentv1.OpenShellResponse_Exit{Exit: &agentv1.ShellExit{Code: 0}}})
			}
			if err := st.Send(&agentv1.OpenShellResponse{Msg: &agentv1.OpenShellResponse_Data{Data: append([]byte("echo:"), x.Data...)}}); err != nil {
				return err
			}
		case *agentv1.OpenShellRequest_Resize:
			f.mu.Lock()
			f.resizes = append(f.resizes, [2]uint32{x.Resize.GetCols(), x.Resize.GetRows()})
			f.mu.Unlock()
		}
	}
}

func (f *fakeShell) opened() []*agentv1.ShellOpen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*agentv1.ShellOpen(nil), f.opens...)
}

func (f *fakeShell) resized() [][2]uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][2]uint32(nil), f.resizes...)
}

// ticket asks for a terminal ticket.
func (b *browser) ticket(account uuid.UUID) string {
	b.e.t.Helper()
	r := b.must(200, "POST", "/api/v1/accounts/"+account.String()+"/terminal", nil)
	t, _ := r["ticket"].(string)
	if t == "" {
		b.e.t.Fatalf("no ticket: %v", r)
	}
	return t
}

// dialTerminal opens the terminal socket; it returns the HTTP status when
// the handshake is refused.
func (b *browser) dialTerminal(account uuid.UUID, ticket, origin string) (*websocket.Conn, int) {
	b.e.t.Helper()
	u := strings.Replace(b.e.srv.URL, "https://", "wss://", 1) + "/ws/v1/accounts/" + account.String() + "/terminal?cols=100&rows=30&ticket=" + ticket
	h := http.Header{}
	h.Set("Origin", origin)
	h.Set("X-Forwarded-For", b.ip)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, res, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPClient: b.c, HTTPHeader: h}) //nolint:bodyclose // closed below when refused; the library owns it otherwise
	if err != nil {
		if res == nil {
			b.e.t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		b.e.t.Logf("dial refused: %d %s", res.StatusCode, body)
		return nil, res.StatusCode
	}
	b.e.t.Cleanup(func() { _ = c.CloseNow() })
	return c, http.StatusSwitchingProtocols
}

// openTerminal gets a ticket, connects and waits until the shell runs.
func (b *browser) openTerminal(account uuid.UUID) *websocket.Conn {
	b.e.t.Helper()
	c, st := b.dialTerminal(account, b.ticket(account), b.e.origin)
	if st != http.StatusSwitchingProtocols {
		b.e.t.Fatalf("dial: %d", st)
	}
	if m := readTerm(b.e.t, c); m.ctl["type"] != "ready" {
		b.e.t.Fatalf("first message = %+v", m)
	}
	return c
}

type termMsg struct {
	binary []byte
	ctl    map[string]any
}

func readTerm(t *testing.T, c *websocket.Conn) termMsg {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	typ, b, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if typ == websocket.MessageBinary {
		return termMsg{binary: b}
	}
	m := map[string]any{}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("control message %q: %v", b, err)
	}
	return termMsg{ctl: m}
}

// expectClosed reads up to the "closed" message and returns its reason.
func expectClosed(t *testing.T, c *websocket.Conn) (reason string, seen []map[string]any) {
	t.Helper()
	for {
		m := readTerm(t, c)
		if m.ctl == nil {
			continue
		}
		seen = append(seen, m.ctl)
		if m.ctl["type"] == "closed" {
			// Keep reading so the close handshake completes, as a browser does.
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			for {
				if _, _, err := c.Read(ctx); err != nil {
					break
				}
			}
			return m.ctl["reason"].(string), seen
		}
	}
}

func (e *env) lastTerminalSession(account uuid.UUID) sqlc.TerminalSession {
	e.t.Helper()
	var s sqlc.TerminalSession
	// The session row is closed just after the socket; give it a moment.
	for range 50 {
		err := e.pool.QueryRow(context.Background(),
			"SELECT id, account_id, user_id, started_at, ended_at, end_reason, ip FROM terminal_sessions WHERE account_id = $1 ORDER BY started_at DESC LIMIT 1", account).
			Scan(&s.ID, &s.AccountID, &s.UserID, &s.StartedAt, &s.EndedAt, &s.EndReason, &s.Ip)
		if err != nil {
			e.t.Fatal(err)
		}
		if s.EndedAt != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	return s
}

func TestTerminalOpenUseAndExit(t *testing.T) {
	agent := &fakeShell{}
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)

	ticket := b.ticket(acc.ID)
	c, st := b.dialTerminal(acc.ID, ticket, e.origin)
	if st != 101 {
		t.Fatalf("dial: %d", st)
	}
	if m := readTerm(t, c); m.ctl["type"] != "ready" {
		t.Fatalf("first message = %+v", m)
	}
	if o := agent.opened(); len(o) != 1 || o[0].GetCols() != 100 || o[0].GetRows() != 30 || o[0].GetAccount().GetName() != acc.Name {
		t.Fatalf("agent open = %v", o)
	}
	ctx := context.Background()
	must(t, c.Write(ctx, websocket.MessageBinary, []byte("ls\n")))
	if m := readTerm(t, c); string(m.binary) != "echo:ls\n" {
		t.Fatalf("echo = %+v", m)
	}
	must(t, c.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","cols":120,"rows":40}`)))
	// A ticket is good once.
	if _, st := b.dialTerminal(acc.ID, ticket, e.origin); st != 403 {
		t.Fatalf("reused ticket: %d", st)
	}
	// One terminal per user per account.
	if _, r := b.do("POST", "/api/v1/accounts/"+acc.ID.String()+"/terminal", nil); r["detail"] != "terminal_already_open" {
		t.Fatalf("second terminal = %v", r)
	}

	must(t, c.Write(ctx, websocket.MessageBinary, []byte("exit\n")))
	reason, seen := expectClosed(t, c)
	if reason != "exited" || seen[0]["type"] != "exit" || seen[0]["code"] != float64(0) {
		t.Fatalf("end = %s %v", reason, seen)
	}
	if got := agent.resized(); len(got) != 1 || got[0] != [2]uint32{120, 40} {
		t.Fatalf("resizes = %v", got)
	}
	s := e.lastTerminalSession(acc.ID)
	if s.UserID != owner.ID || s.EndReason == nil || *s.EndReason != "exited" || s.Ip == nil {
		t.Fatalf("session row = %+v", s)
	}
	if e.auditCount("terminal.open", acc.ID.String()) != 1 || e.auditCount("terminal.close", acc.ID.String()) != 1 {
		t.Fatal("open and close not audited")
	}
	// Closed: a new one may be opened.
	b.ticket(acc.ID)
}

func TestTerminalAccessRules(t *testing.T) {
	agent := &fakeShell{}
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	path := "/api/v1/accounts/" + acc.ID.String() + "/terminal"

	_, otherEmail := e.createUser(authz.RoleUser)
	ob := e.browser()
	ob.login(otherEmail)
	ob.must(404, "POST", path, nil)
	e.browser().must(401, "POST", path, nil)

	b := e.browser()
	b.login(email)
	// Step-up: a sign-in confirmation from the last 5 minutes.
	e.expireReauth(b)
	if _, r := b.do("POST", path, nil); r["detail"] != "reauth_required" {
		t.Fatalf("without step-up = %v", r)
	}
	b.must(204, "POST", "/api/v1/auth/reauth", map[string]string{"password": testPassword})
	ticket := b.ticket(acc.ID)

	// The ticket counts only with the session it was issued to, from the
	// panel's origin, for its account.
	other := e.browser()
	other.login(email)
	if _, st := other.dialTerminal(acc.ID, ticket, e.origin); st != 403 {
		t.Fatalf("ticket from another session: %d", st)
	}
	ticket = b.ticket(acc.ID)
	if _, st := b.dialTerminal(acc.ID, ticket, "https://evil.example"); st != 403 {
		t.Fatalf("cross-origin: %d", st)
	}
	ticket = b.ticket(acc.ID)
	if _, st := b.dialTerminal(uuid.New(), ticket, e.origin); st != 403 {
		t.Fatalf("ticket for another account: %d", st)
	}
	if _, st := b.dialTerminal(acc.ID, "made-up", e.origin); st != 403 {
		t.Fatalf("made-up ticket: %d", st)
	}
	if n := len(agent.opened()); n != 0 {
		t.Fatalf("agent reached %d times", n)
	}

	ctx := context.Background()
	if _, err := e.q.SetHostingAccountState(ctx, sqlc.SetHostingAccountStateParams{ID: acc.ID, Status: "suspended", DesiredStatus: "suspended"}); err != nil {
		t.Fatal(err)
	}
	if _, r := b.do("POST", path, nil); r["detail"] != "account_suspended" {
		t.Fatalf("suspended = %v", r)
	}
}

func TestTerminalEnds(t *testing.T) {
	oldIdle, oldTick, oldRecheck := terminalIdleAfter, terminalTickEvery, terminalRecheckEvery
	terminalIdleAfter, terminalTickEvery, terminalRecheckEvery = 2*time.Second, 100*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { terminalIdleAfter, terminalTickEvery, terminalRecheckEvery = oldIdle, oldTick, oldRecheck })

	agent := &fakeShell{}
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)

	// No input for the idle time: warned, then closed.
	c := b.openTerminal(acc.ID)
	reason, seen := expectClosed(t, c)
	if reason != "idle" || seen[0]["type"] != "idle_warning" {
		t.Fatalf("idle end = %s %v", reason, seen)
	}
	if s := e.lastTerminalSession(acc.ID); *s.EndReason != "idle" {
		t.Fatalf("row = %v", *s.EndReason)
	}

	// Signing out ends the terminal.
	c = b.openTerminal(acc.ID)
	b.must(200, "POST", "/api/v1/auth/logout", nil)
	if reason, _ := expectClosed(t, c); reason != "session_ended" {
		t.Fatalf("after sign-out: %s", reason)
	}

	// Suspending the account ends it too.
	b.login(email)
	c = b.openTerminal(acc.ID)
	if _, err := e.q.SetHostingAccountState(context.Background(), sqlc.SetHostingAccountStateParams{ID: acc.ID, Status: "suspended", DesiredStatus: "suspended"}); err != nil {
		t.Fatal(err)
	}
	if reason, _ := expectClosed(t, c); reason != "account_unavailable" {
		t.Fatalf("after suspension: %s", reason)
	}
	if _, err := e.q.SetHostingAccountState(context.Background(), sqlc.SetHostingAccountStateParams{ID: acc.ID, Status: "active", DesiredStatus: "active"}); err != nil {
		t.Fatal(err)
	}

	// The agent refusing is reported with its code.
	agent.mu.Lock()
	agent.fail = status.Error(codes.FailedPrecondition, "runtime_not_running")
	agent.mu.Unlock()
	c, st := b.dialTerminal(acc.ID, b.ticket(acc.ID), e.origin)
	if st != http.StatusSwitchingProtocols {
		t.Fatalf("dial: %d", st)
	}
	reason, seen = expectClosed(t, c)
	if reason != "account_unavailable" || seen[0]["type"] != "error" || seen[0]["code"] != "runtime_not_running" {
		t.Fatalf("agent refused: %s %v", reason, seen)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
