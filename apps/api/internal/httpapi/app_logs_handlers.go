package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/auth"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

// Live app logs (PLAN P2-D9, Phase 2a step 4). The output of the live
// release's container: the last lines, then new ones as they come, until
// the container stops or is replaced by a deploy (then "end": the browser
// reconnects and follows the new one). Logs are read-only, so the socket
// works like the job log's: same origin, the session and the right to see
// the app, both checked again every 30 s, and at most an hour.
//
// Messages (JSON text): {"type":"ready","release":N},
// {"type":"line","stream":"out"|"err","t":<unix ms, 0 if unknown>,"text":…},
// {"type":"end"} and {"type":"error","code":…}.

const (
	appLogsDefaultTail = 200
	appLogsMaxTail     = 1000
)

// wsAppLogRecheck is how often the session and the app are checked again
// (shorter in tests).
var wsAppLogRecheck = wsSessionRecheck

type logMsg struct {
	Type    string `json:"type"`
	Stream  string `json:"stream,omitempty"`
	T       int64  `json:"t,omitempty"`
	Text    string `json:"text,omitempty"`
	Code    string `json:"code,omitempty"`
	Release int32  `json:"release,omitempty"`
}

func (s *Server) wsAppLogs(w http.ResponseWriter, r *http.Request) {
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
	app, a, err := s.loadAppFor(ctx, id, false)
	if err != nil {
		writeProblem(w, statusOf(err), "not_found")
		return
	}
	if err := s.limit(ctx, ratelimit.AppLogsPerUser, p.UserID.String()); err != nil {
		writeProblem(w, http.StatusTooManyRequests, "rate_limited")
		return
	}
	tail := appLogsDefaultTail
	if v := r.URL.Query().Get("tail"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > appLogsMaxTail {
			writeProblem(w, http.StatusUnprocessableEntity, "invalid_tail")
			return
		}
		tail = n
	}

	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	var originHost []string
	if u, err := url.Parse(s.Cfg.Origin()); err == nil {
		originHost = []string{u.Host}
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled, OriginPatterns: originHost})
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()
	c.SetReadLimit(1024)
	ctx, cancel := context.WithTimeout(ctx, wsMaxDuration)
	defer cancel()
	ctx = c.CloseRead(ctx) // the browser only listens

	var wmu sync.Mutex
	send := func(m logMsg) error {
		b, _ := json.Marshal(m)
		wmu.Lock()
		defer wmu.Unlock()
		wctx, wcancel := context.WithTimeout(ctx, wsWriteTimeout)
		defer wcancel()
		return c.Write(wctx, websocket.MessageText, b)
	}
	fail := func(code string) {
		_ = send(logMsg{Type: "error", Code: code})
		_ = c.Close(websocket.StatusNormalClosure, code)
	}

	port, err := s.Q.LiveReleasePort(ctx, app.ID)
	if err != nil {
		fail("internal")
		return
	}
	if app.CurrentReleaseID == nil || port == 0 {
		fail("app_not_running")
		return
	}
	rel, err := s.Q.GetAppRelease(ctx, *app.CurrentReleaseID)
	if err != nil {
		fail("app_not_running")
		return
	}
	if send(logMsg{Type: "ready", Release: rel.Number}) != nil {
		return
	}

	// The session and the right to see the app, again every 30 s.
	cookie, _ := r.Cookie(auth.SessionCookie)
	sctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	errEnded := errors.New("session_ended")
	go func() {
		t := time.NewTicker(wsAppLogRecheck)
		defer t.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-t.C:
				if !s.appLogsStillAllowed(sctx, cookie, app.ID) {
					stop(errEnded)
					return
				}
			}
		}
	}()

	err = s.Agent.AppLogs(sctx, jobs.AgentApp(a, app), rel.ID.String(), uint32(port), uint32(tail), true, //nolint:gosec // bounded above
		func(l *agentv1.AppLogsResponse) error {
			m := logMsg{Type: "line", Stream: "out", Text: l.GetText()}
			if l.GetStderr() {
				m.Stream = "err"
			}
			if n := l.GetUnixNano(); n > 0 {
				m.T = n / int64(time.Millisecond)
			}
			return send(m)
		})
	switch {
	case errors.Is(context.Cause(sctx), errEnded):
		_ = c.Close(websocket.StatusPolicyViolation, "session ended")
	case ctx.Err() != nil:
		_ = c.Close(websocket.StatusNormalClosure, "")
	case err != nil:
		fail(agentclient.ErrorCode(err))
	default:
		_ = send(logMsg{Type: "end"})
		_ = c.Close(websocket.StatusNormalClosure, "end")
	}
}

// appLogsStillAllowed re-checks the session and that the user may still see
// the app.
func (s *Server) appLogsStillAllowed(ctx context.Context, cookie *http.Cookie, appID uuid.UUID) bool {
	if cookie == nil {
		return false
	}
	p, err := s.Sessions.Load(ctx, cookie.Value)
	if err != nil || p.State != reqctx.StateActive {
		return false
	}
	info := *reqctx.From(ctx)
	info.Principal = p
	_, _, err = s.loadAppFor(reqctx.With(ctx, &info), appID, false)
	return err == nil
}
