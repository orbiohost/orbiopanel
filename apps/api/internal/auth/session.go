package auth

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

// SessionCookie uses the __Host- prefix: the browser enforces Secure, Path=/
// and no Domain attribute, so a sibling subdomain cannot set or read it.
const SessionCookie = "__Host-orbio_session"

const (
	mfaPendingTTL = 5 * time.Minute
	cacheTTL      = 30 * time.Second
	touchEvery    = time.Minute
)

// ErrNoSession means the cookie is missing, malformed, expired, idle or revoked.
var ErrNoSession = errors.New("no valid session")

// SessionStore creates, loads and revokes sessions.
type SessionStore struct {
	q        *sqlc.Queries
	rdb      redis.UniversalClient
	idle     time.Duration
	absolute time.Duration
	now      func() time.Time
}

// NewSessionStore returns a store.
func NewSessionStore(q *sqlc.Queries, rdb redis.UniversalClient, idle, absolute time.Duration) *SessionStore {
	return &SessionStore{q: q, rdb: rdb, idle: idle, absolute: absolute, now: time.Now}
}

func cacheKey(hash []byte) string { return "sess:" + hex.EncodeToString(hash) }

// Create starts a session and returns the raw cookie token (never stored).
func (s *SessionStore) Create(ctx context.Context, userID uuid.UUID, state string, reauthed bool) (string, sqlc.Session, error) {
	info := reqctx.From(ctx)
	token := NewToken()
	ttl := s.absolute
	if state == reqctx.StateMFAPending {
		ttl = mfaPendingTTL
	}
	var reauth *time.Time
	if reauthed {
		n := s.now()
		reauth = &n
	}
	ua := info.UserAgent
	if len(ua) > 512 {
		ua = ua[:512]
	}
	sess, err := s.q.CreateSession(ctx, sqlc.CreateSessionParams{
		UserID: userID, TokenHash: HashToken(token), State: state,
		ExpiresAt: s.now().Add(ttl), Ip: info.IPPtr(), UserAgent: ua, ReauthAt: reauth,
	})
	return token, sess, err
}

// Load resolves a cookie token to a principal, enforcing absolute expiry,
// idle timeout, user status and revocation.
func (s *SessionStore) Load(ctx context.Context, token string) (*reqctx.Principal, error) {
	if !ValidTokenFormat(token) {
		return nil, ErrNoSession
	}
	hash := HashToken(token)
	now := s.now()

	if b, err := s.rdb.Get(ctx, cacheKey(hash)).Bytes(); err == nil {
		var p reqctx.Principal
		if json.Unmarshal(b, &p) == nil && now.Before(p.ExpiresAt) && now.Sub(p.LastSeen) < s.idle {
			s.touch(ctx, &p, now)
			return &p, nil
		}
	}

	row, err := s.q.GetSessionByTokenHash(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoSession
	} else if err != nil {
		return nil, err
	}
	if row.UserStatus != "active" {
		_ = s.Revoke(ctx, row.ID)
		return nil, ErrNoSession
	}
	if now.Sub(row.LastSeenAt) >= s.idle {
		_ = s.Revoke(ctx, row.ID)
		return nil, ErrNoSession
	}
	p := &reqctx.Principal{
		SessionID: row.ID, TokenHash: hash, UserID: row.UserID, Role: row.Role, State: row.State,
		Email: row.Email, Name: row.Name, Locale: row.Locale, Theme: row.Theme,
		ReauthAt: row.ReauthAt, LastSeen: row.LastSeenAt, ExpiresAt: row.ExpiresAt,
	}
	s.touch(ctx, p, now)
	s.cache(ctx, p)
	return p, nil
}

// touch updates last_seen at most once a minute, so idle timeout works
// without a write per request.
func (s *SessionStore) touch(ctx context.Context, p *reqctx.Principal, now time.Time) {
	if now.Sub(p.LastSeen) < touchEvery {
		return
	}
	if err := s.q.TouchSession(ctx, p.SessionID); err == nil {
		p.LastSeen = now
		s.cache(ctx, p)
	}
}

func (s *SessionStore) cache(ctx context.Context, p *reqctx.Principal) {
	if b, err := json.Marshal(p); err == nil {
		_ = s.rdb.Set(ctx, cacheKey(p.TokenHash), b, cacheTTL).Err()
	}
}

// Invalidate drops cached copies of the given sessions (after any change).
func (s *SessionStore) Invalidate(ctx context.Context, hashes ...[]byte) {
	if len(hashes) == 0 {
		return
	}
	keys := make([]string, len(hashes))
	for i, h := range hashes {
		keys[i] = cacheKey(h)
	}
	_ = s.rdb.Del(ctx, keys...).Err()
}

// Revoke ends one session.
func (s *SessionStore) Revoke(ctx context.Context, id uuid.UUID) error {
	h, err := s.q.RevokeSession(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	s.Invalidate(ctx, h)
	return nil
}

// RevokeAllForUser ends every session of a user (password reset, disable).
func (s *SessionStore) RevokeAllForUser(ctx context.Context, userID uuid.UUID) error {
	hs, err := s.q.RevokeAllUserSessions(ctx, userID)
	if err != nil {
		return err
	}
	s.Invalidate(ctx, hs...)
	return nil
}

// RevokeOthers ends every session of a user except keep.
func (s *SessionStore) RevokeOthers(ctx context.Context, userID, keep uuid.UUID) (int, error) {
	hs, err := s.q.RevokeOtherUserSessions(ctx, sqlc.RevokeOtherUserSessionsParams{UserID: userID, ID: keep})
	if err != nil {
		return 0, err
	}
	s.Invalidate(ctx, hs...)
	return len(hs), nil
}

// MarkReauth records a successful step-up re-authentication.
func (s *SessionStore) MarkReauth(ctx context.Context, p *reqctx.Principal) error {
	if err := s.q.SetSessionReauth(ctx, p.SessionID); err != nil {
		return err
	}
	s.Invalidate(ctx, p.TokenHash)
	return nil
}

// Cookie builds the session cookie. No Max-Age: it is a browser-session cookie;
// the server enforces idle and absolute expiry.
func Cookie(token string) *http.Cookie {
	return &http.Cookie{
		Name: SessionCookie, Value: token, Path: "/",
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	}
}

// ClearCookie expires the session cookie.
func ClearCookie() *http.Cookie {
	c := Cookie("") //nolint:gosec // G124: Cookie sets Secure, HttpOnly and SameSite=Strict
	c.MaxAge = -1
	return c
}
