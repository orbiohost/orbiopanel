package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/auth"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

const (
	wsMaxDuration    = time.Hour
	wsSessionRecheck = 30 * time.Second
	wsWriteTimeout   = 10 * time.Second
)

func statusOf(err error) int {
	var se huma.StatusError
	if errors.As(err, &se) {
		return se.GetStatus()
	}
	return http.StatusInternalServerError
}

func isTerminal(status string) bool {
	return status == jobs.StatusSucceeded || status == jobs.StatusFailed || status == "cancelled"
}

// wsJob streams a job's log history and then live events.
//
// Security: same-origin check (browsers always send Origin on WebSocket
// handshakes and cookies alone would otherwise allow cross-site hijacking),
// active session, ownership check, periodic re-validation of the session so
// a revoked session stops receiving data within 30 s, and a 1 h cap.
func (s *Server) wsJob(w http.ResponseWriter, r *http.Request) {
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
	job, err := s.loadJobFor(ctx, id)
	if err != nil {
		st := statusOf(err)
		code := "not_found"
		if st == http.StatusUnauthorized {
			code = "unauthorized"
		}
		writeProblem(w, st, code)
		return
	}
	cookie, _ := r.Cookie(auth.SessionCookie)

	// Long-lived connection: lift the server's per-request deadlines.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }() // already closed normally on the happy path
	c.SetReadLimit(1024)

	ctx, cancel := context.WithTimeout(ctx, wsMaxDuration)
	defer cancel()
	ctx = c.CloseRead(ctx) // we never read client messages; this handles pings/close

	send := func(e jobs.Event) error {
		b, _ := json.Marshal(e)
		wctx, wcancel := context.WithTimeout(ctx, wsWriteTimeout)
		defer wcancel()
		return c.Write(wctx, websocket.MessageText, b)
	}

	// Subscribe before reading history so no event falls in the gap.
	sub := s.Redis.Subscribe(ctx, jobs.Channel(id))
	defer sub.Close()
	if _, err := sub.Receive(ctx); err != nil {
		_ = c.Close(websocket.StatusInternalError, "subscribe failed")
		return
	}
	live := sub.Channel()

	var lastID int64
	for {
		rows, err := s.Q.ListJobLogs(ctx, sqlc.ListJobLogsParams{JobID: id, AfterID: lastID, Lim: 1000})
		if err != nil {
			_ = c.Close(websocket.StatusInternalError, "history failed")
			return
		}
		for _, l := range rows {
			if send(jobs.Event{Type: "log", ID: l.ID, At: l.At, Level: l.Level, Line: l.Line}) != nil {
				return
			}
			lastID = l.ID
		}
		if len(rows) < 1000 {
			break
		}
	}
	if job, err = s.Q.GetJob(ctx, id); err == nil {
		e := jobs.Event{Type: "status", Status: job.Status, Progress: job.Progress}
		if job.Error != nil {
			e.Error = *job.Error
		}
		if send(e) != nil {
			return
		}
		if isTerminal(job.Status) {
			_ = c.Close(websocket.StatusNormalClosure, "done")
			return
		}
	}

	recheck := time.NewTicker(wsSessionRecheck)
	defer recheck.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = c.Close(websocket.StatusNormalClosure, "")
			return
		case <-recheck.C:
			if cookie == nil {
				_ = c.Close(websocket.StatusPolicyViolation, "session ended")
				return
			}
			p, err := s.Sessions.Load(ctx, cookie.Value)
			if err != nil || p.State != reqctx.StateActive {
				_ = c.Close(websocket.StatusPolicyViolation, "session ended")
				return
			}
		case msg, ok := <-live:
			if !ok {
				return
			}
			var e jobs.Event
			if json.Unmarshal([]byte(msg.Payload), &e) != nil {
				continue
			}
			if e.Type == "log" {
				if e.ID <= lastID {
					continue // already sent from history
				}
				lastID = e.ID
			}
			if send(e) != nil {
				return
			}
			if e.Type == "status" && isTerminal(e.Status) {
				_ = c.Close(websocket.StatusNormalClosure, "done")
				return
			}
		}
	}
}
