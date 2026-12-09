// Package reqctx carries per-request facts (request ID, client IP, the
// authenticated principal, the response writer for cookies) through context.
package reqctx

import (
	"context"
	"net/http"
	"net/netip"
	"time"

	"github.com/google/uuid"
)

// Session states.
const (
	StateActive     = "active"
	StateMFAPending = "mfa_pending"
)

// Principal is the authenticated caller, loaded from the session cookie.
type Principal struct {
	SessionID uuid.UUID  `json:"sid"`
	TokenHash []byte     `json:"th"`
	UserID    uuid.UUID  `json:"uid"`
	Role      string     `json:"role"`
	State     string     `json:"state"`
	Email     string     `json:"email"`
	Name      string     `json:"name"`
	Locale    string     `json:"locale"`
	Theme     string     `json:"theme"`
	ReauthAt  *time.Time `json:"reauth_at,omitempty"`
	LastSeen  time.Time  `json:"last_seen"`
	ExpiresAt time.Time  `json:"expires_at"`
}

// RecentlyReauthenticated reports whether a step-up happened within window.
func (p *Principal) RecentlyReauthenticated(window time.Duration, now time.Time) bool {
	return p.ReauthAt != nil && now.Sub(*p.ReauthAt) <= window && !p.ReauthAt.After(now.Add(time.Minute))
}

// Info is attached to every request by middleware.
type Info struct {
	RequestID string
	IP        netip.Addr
	UserAgent string
	W         http.ResponseWriter
	Principal *Principal // nil when no valid session cookie
}

type key struct{}

// With stores info in ctx.
func With(ctx context.Context, i *Info) context.Context { return context.WithValue(ctx, key{}, i) }

// From returns the request info; never nil (returns an empty Info outside HTTP).
func From(ctx context.Context) *Info {
	if i, ok := ctx.Value(key{}).(*Info); ok {
		return i
	}
	return &Info{}
}

// IPPtr returns the client IP as a pointer suitable for nullable inet columns.
func (i *Info) IPPtr() *netip.Addr {
	if !i.IP.IsValid() {
		return nil
	}
	a := i.IP
	return &a
}

// UserIDPtr returns the principal's user ID or nil.
func (i *Info) UserIDPtr() *uuid.UUID {
	if i.Principal == nil {
		return nil
	}
	u := i.Principal.UserID
	return &u
}

// SetCookie writes a cookie on the response, if one is attached.
func (i *Info) SetCookie(c *http.Cookie) {
	if i.W != nil {
		http.SetCookie(i.W, c)
	}
}
