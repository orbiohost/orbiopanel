package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/auth"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

// The web terminal (PLAN P1-D10). Opening one takes two steps, because a
// browser cannot read the HTTP status of a refused WebSocket handshake:
//
//  1. POST /api/v1/accounts/{id}/terminal makes every check with a proper
//     error (permission, step-up, rate limit, one terminal per user per
//     account) and returns a ticket that is good once, for 30 seconds.
//  2. GET /ws/v1/accounts/{id}/terminal?ticket=… (WebSocket) redeems it. The
//     ticket only counts together with the session it was issued to.
//
// On the socket, binary messages are terminal bytes both ways. Text messages
// are JSON: {"type":"resize","cols":…,"rows":…} from the browser, and
// {"type":"ready"|"idle_warning"|"exit"|"error"|"closed", …} from the server.
// Keystrokes and output are never logged or stored; the start, the end and
// why it ended are (terminal_sessions and the audit log).

const (
	terminalIdle        = 15 * time.Minute
	terminalIdleWarning = time.Minute // before closing for idleness
	terminalMaxDuration = 4 * time.Hour
	terminalTicketTTL   = 30 * time.Second
	terminalLockTTL     = 90 * time.Second
	terminalRecheck     = 30 * time.Second
	terminalTick        = 5 * time.Second
	terminalMaxMessage  = 64 << 10
	terminalMaxCols     = 1000
	terminalMaxRows     = 500
)

// terminalEndWait is how long opening waits for an earlier terminal to end.
const terminalEndWait = 2 * time.Second

// Overridden by tests.
var (
	terminalIdleAfter    = terminalIdle
	terminalTickEvery    = terminalTick
	terminalRecheckEvery = terminalRecheck
)

func terminalTicketKey(ticket string) string {
	h := sha256.Sum256([]byte(ticket))
	return "terminal:ticket:" + hex.EncodeToString(h[:])
}

func terminalLockKey(user, account uuid.UUID) string {
	return "terminal:open:" + user.String() + ":" + account.String()
}

type terminalTicket struct {
	User    uuid.UUID `json:"u"`
	Session uuid.UUID `json:"s"`
	Account uuid.UUID `json:"a"`
}

// The lock is released or extended only by its holder.
var (
	terminalUnlock  = redis.NewScript(`if redis.call("get", KEYS[1]) == ARGV[1] then return redis.call("del", KEYS[1]) end return 0`)
	terminalRefresh = redis.NewScript(`if redis.call("get", KEYS[1]) == ARGV[1] then return redis.call("pexpire", KEYS[1], ARGV[2]) end return 0`)
)

// terminalAccount loads an account the caller may open a terminal in, and
// refuses one that is being deleted or is suspended.
func (s *Server) terminalAccount(ctx context.Context, id uuid.UUID) (sqlc.HostingAccount, error) {
	a, _, err := s.loadAccountFor(ctx, id, authz.TerminalOpen)
	if err != nil {
		return a, err
	}
	return a, terminalAccountState(a)
}

func terminalAccountState(a sqlc.HostingAccount) error {
	if a.Status == jobs.AccountDeleting || a.DesiredStatus == jobs.DesireDeleted {
		return apiErr(http.StatusConflict, "account_deleting")
	}
	if a.Status == jobs.AccountSuspended || a.DesiredStatus == jobs.DesireSuspended {
		return apiErr(http.StatusConflict, "account_suspended")
	}
	return nil
}

func (s *Server) registerTerminal() {
	type in struct {
		ID uuid.UUID `path:"id"`
	}
	type out struct {
		Body struct {
			Ticket    string    `json:"ticket"`
			ExpiresAt time.Time `json:"expires_at"`
		}
	}
	o := op("openTerminal", http.MethodPost, "/api/v1/accounts/{id}/terminal",
		"Get a ticket to open a terminal (step-up required)", []string{"terminal"}, false)
	huma.Register(s.api, o, func(ctx context.Context, in *in) (*out, error) {
		p, err := s.active(ctx)
		if err != nil {
			return nil, err
		}
		a, err := s.terminalAccount(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if err := s.requireReauth(p); err != nil {
			return nil, err
		}
		if err := s.limit(ctx, ratelimit.TerminalPerUser, p.UserID.String()); err != nil {
			return nil, err
		}
		// One that was closed a moment ago may still be ending.
		for wait := terminalEndWait; ; wait -= 100 * time.Millisecond {
			n, err := s.Redis.Exists(ctx, terminalLockKey(p.UserID, a.ID)).Result()
			if err != nil {
				return nil, apiErr(http.StatusServiceUnavailable, "unavailable")
			}
			if n == 0 {
				break
			}
			if wait <= 0 {
				return nil, apiErr(http.StatusConflict, "terminal_already_open")
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		ticket := base64.RawURLEncoding.EncodeToString(b)
		v, _ := json.Marshal(terminalTicket{User: p.UserID, Session: p.SessionID, Account: a.ID})
		if err := s.Redis.Set(ctx, terminalTicketKey(ticket), v, terminalTicketTTL).Err(); err != nil {
			return nil, apiErr(http.StatusServiceUnavailable, "unavailable")
		}
		res := &out{}
		res.Body.Ticket = ticket
		res.Body.ExpiresAt = s.now().Add(terminalTicketTTL)
		return res, nil
	})
}

// termSize parses the initial size; empty means the default.
func termSize(cols, rows string) (uint32, uint32, bool) {
	parse := func(v string, def, maxV uint64) (uint32, bool) {
		if v == "" {
			return uint32(def), true //nolint:gosec // small constants
		}
		n, err := strconv.ParseUint(v, 10, 32)
		if err != nil || n == 0 || n > maxV {
			return 0, false
		}
		return uint32(n), true
	}
	c, ok1 := parse(cols, 80, terminalMaxCols)
	r, ok2 := parse(rows, 24, terminalMaxRows)
	return c, r, ok1 && ok2
}

// wsTerminal redeems a ticket and connects the socket to a shell.
func (s *Server) wsTerminal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.Header.Get("Origin") != s.Cfg.Origin() {
		writeProblem(w, http.StatusForbidden, "origin_forbidden")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeProblem(w, http.StatusNotFound, "not_found")
		return
	}
	p, err := s.active(ctx)
	if err != nil {
		writeProblem(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	cols, rows, ok := termSize(r.URL.Query().Get("cols"), r.URL.Query().Get("rows"))
	if !ok {
		writeProblem(w, http.StatusUnprocessableEntity, "invalid_terminal_size")
		return
	}
	// The ticket is spent whatever happens next.
	raw, err := s.Redis.GetDel(ctx, terminalTicketKey(r.URL.Query().Get("ticket"))).Bytes()
	var t terminalTicket
	if err != nil || json.Unmarshal(raw, &t) != nil || t.User != p.UserID || t.Session != p.SessionID || t.Account != id {
		writeProblem(w, http.StatusForbidden, "terminal_ticket_invalid")
		return
	}
	// Check again: the ticket is a few seconds old at most, but permissions
	// and the account may have changed.
	a, err := s.terminalAccount(ctx, id)
	if err != nil {
		writeProblem(w, statusOf(err), "forbidden")
		return
	}

	lockKey := terminalLockKey(p.UserID, a.ID)
	lockVal := uuid.NewString()
	got, err := s.Redis.SetNX(ctx, lockKey, lockVal, terminalLockTTL).Result()
	if err != nil {
		writeProblem(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	if !got {
		writeProblem(w, http.StatusConflict, "terminal_already_open")
		return
	}
	bg := context.WithoutCancel(ctx) // for the bookkeeping after the end
	unlock := func() { _ = terminalUnlock.Run(bg, s.Redis, []string{lockKey}, lockVal).Err() }
	// Holding the lock, no other session of this user here is live.
	_ = s.Q.EndLostTerminalSessions(ctx, sqlc.EndLostTerminalSessionsParams{UserID: p.UserID, AccountID: a.ID})
	row, err := s.Q.StartTerminalSession(ctx, sqlc.StartTerminalSessionParams{AccountID: a.ID, UserID: p.UserID, Ip: reqctx.From(ctx).IPPtr()})
	if err != nil {
		unlock()
		writeProblem(w, http.StatusInternalServerError, "internal")
		return
	}
	started := s.now()
	reason := "agent_error"
	auditMeta := map[string]any{"terminal_session": row.ID.String()}
	// end records the end and frees the lock. It runs before the browser is
	// told, so reconnecting at once is not refused as a second terminal.
	end := sync.OnceFunc(func() {
		_ = s.Q.EndTerminalSession(bg, sqlc.EndTerminalSessionParams{ID: row.ID, EndReason: &reason})
		_ = s.Audit.Write(bg, audit.Entry{Action: "terminal.close", TargetType: "hosting_account", TargetID: a.ID.String(), Metadata: map[string]any{
			"terminal_session": row.ID.String(), "reason": reason, "duration_s": int(s.now().Sub(started).Seconds()),
		}})
		unlock()
	})
	defer end()

	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	// Origin was checked against the panel's configured origin above; the
	// library's own check compares it with Host, which differs behind a proxy.
	var originHost []string
	if u, err := url.Parse(s.Cfg.Origin()); err == nil {
		originHost = []string{u.Host}
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled, OriginPatterns: originHost})
	if err != nil {
		reason = "closed"
		return
	}
	defer func() { _ = c.CloseNow() }()
	c.SetReadLimit(terminalMaxMessage)

	sctx, cancel := context.WithTimeout(ctx, terminalMaxDuration)
	defer cancel()
	var wmu sync.Mutex
	write := func(typ websocket.MessageType, b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		wctx, wcancel := context.WithTimeout(sctx, wsWriteTimeout)
		defer wcancel()
		return c.Write(wctx, typ, b)
	}
	control := func(v map[string]any) error {
		b, _ := json.Marshal(v)
		return write(websocket.MessageText, b)
	}
	closeWith := func(code websocket.StatusCode) {
		end()
		_ = control(map[string]any{"type": "closed", "reason": reason})
		_ = c.Close(code, reason)
	}

	sh, err := s.Agent.OpenShell(sctx, agentAccount(a), cols, rows)
	if err != nil {
		code := agentclient.ErrorCode(err)
		if code == "runtime_not_running" {
			reason = "account_unavailable"
		}
		_ = s.Audit.Write(bg, audit.Entry{Action: "terminal.open", TargetType: "hosting_account", TargetID: a.ID.String(), Result: audit.Error,
			Metadata: map[string]any{"terminal_session": row.ID.String(), "code": code}})
		_ = control(map[string]any{"type": "error", "code": code})
		closeWith(websocket.StatusTryAgainLater)
		return
	}
	defer sh.Close()
	_ = s.Audit.Write(bg, audit.Entry{Action: "terminal.open", TargetType: "hosting_account", TargetID: a.ID.String(), Metadata: auditMeta})
	if control(map[string]any{"type": "ready"}) != nil {
		reason = "closed"
		return
	}

	ends := make(chan string, 4)
	var lastInput atomic.Int64
	lastInput.Store(s.now().UnixNano())

	// Agent → browser.
	go func() {
		for {
			m, err := sh.Recv()
			if err != nil {
				ends <- "agent_error"
				return
			}
			if e := m.GetExit(); e != nil {
				_ = control(map[string]any{"type": "exit", "code": e.GetCode()})
				ends <- "exited"
				return
			}
			if d := m.GetData(); len(d) > 0 && write(websocket.MessageBinary, d) != nil {
				ends <- "closed"
				return
			}
		}
	}()
	// Browser → agent.
	go func() {
		for {
			typ, b, err := c.Read(sctx)
			if err != nil {
				ends <- "closed"
				return
			}
			if typ == websocket.MessageBinary {
				lastInput.Store(s.now().UnixNano())
				if sh.Write(b) != nil {
					ends <- "agent_error"
					return
				}
				continue
			}
			var m struct {
				Type       string `json:"type"`
				Cols, Rows uint32
			}
			if json.Unmarshal(b, &m) != nil || m.Type != "resize" {
				ends <- "closed"
				return
			}
			if m.Cols >= 1 && m.Cols <= terminalMaxCols && m.Rows >= 1 && m.Rows <= terminalMaxRows {
				_ = sh.Resize(m.Cols, m.Rows)
			}
		}
	}()
	// Liveness: a browser that vanished must not hold the lock.
	go func() {
		t := time.NewTicker(terminalRecheckEvery)
		defer t.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-t.C:
				pctx, pcancel := context.WithTimeout(sctx, 10*time.Second)
				err := c.Ping(pctx)
				pcancel()
				if err != nil {
					ends <- "closed"
					return
				}
			}
		}
	}()

	cookie, _ := r.Cookie(auth.SessionCookie)
	tick := time.NewTicker(terminalTickEvery)
	defer tick.Stop()
	lastCheck := s.now()
	warned := false
	for {
		select {
		case reason = <-ends:
			code := websocket.StatusNormalClosure
			if reason == "agent_error" {
				code = websocket.StatusInternalError
			}
			if reason != "closed" {
				closeWith(code)
			}
			return
		case <-sctx.Done():
			reason = "server_stopped"
			if errors.Is(sctx.Err(), context.DeadlineExceeded) {
				reason = "max_duration"
			}
			_ = c.Close(websocket.StatusNormalClosure, reason)
			return
		case <-tick.C:
			now := s.now()
			idle := now.Sub(time.Unix(0, lastInput.Load()))
			if idle >= terminalIdleAfter {
				reason = "idle"
				closeWith(websocket.StatusNormalClosure)
				return
			}
			if idle >= terminalIdleAfter-terminalIdleWarning {
				if !warned {
					warned = true
					_ = control(map[string]any{"type": "idle_warning", "seconds": int((terminalIdleAfter - idle).Seconds())})
				}
			} else {
				warned = false
			}
			if now.Sub(lastCheck) < terminalRecheckEvery {
				continue
			}
			lastCheck = now
			if why := s.terminalStillAllowed(sctx, cookie, a.ID); why != "" {
				reason = why
				closeWith(websocket.StatusPolicyViolation)
				return
			}
			_ = terminalRefresh.Run(sctx, s.Redis, []string{lockKey}, lockVal, terminalLockTTL.Milliseconds()).Err()
		}
	}
}

// terminalStillAllowed re-checks the session and the account; it returns
// why the terminal must close, or "".
func (s *Server) terminalStillAllowed(ctx context.Context, cookie *http.Cookie, account uuid.UUID) string {
	if cookie == nil {
		return "session_ended"
	}
	if p, err := s.Sessions.Load(ctx, cookie.Value); err != nil || p.State != reqctx.StateActive {
		return "session_ended"
	}
	a, err := s.Q.GetHostingAccount(ctx, account)
	if err != nil || terminalAccountState(a) != nil {
		return "account_unavailable"
	}
	return ""
}
