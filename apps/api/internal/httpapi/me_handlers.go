package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/auth"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

type meBody struct {
	ID          uuid.UUID `json:"id"`
	Email       string    `json:"email"`
	Name        string    `json:"name"`
	Role        string    `json:"role" enum:"admin,reseller,user"`
	Locale      string    `json:"locale" enum:"en,hi"`
	Theme       string    `json:"theme" enum:"light,dark,system"`
	HasPassword bool      `json:"has_password"`
	MFA         struct {
		TOTP                 bool  `json:"totp"`
		Passkeys             int64 `json:"passkeys"`
		BackupCodesRemaining int64 `json:"backup_codes_remaining"`
	} `json:"mfa"`
	ReauthValidUntil *time.Time `json:"reauth_valid_until,omitempty"`
	SessionID        uuid.UUID  `json:"session_id"`
}

type meOut struct{ Body meBody }

func (s *Server) buildMe(ctx context.Context, u sqlc.User, sessionID uuid.UUID, reauthAt *time.Time) (*meOut, error) {
	o := &meOut{}
	b := &o.Body
	b.ID, b.Email, b.Name, b.Role, b.Locale, b.Theme = u.ID, u.Email, u.Name, u.Role, u.Locale, u.Theme
	b.HasPassword = u.PasswordHash != nil
	b.SessionID = sessionID
	t, err := s.Q.GetTOTP(ctx, u.ID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, errInternal()
	}
	b.MFA.TOTP = err == nil && t.ConfirmedAt != nil
	if b.MFA.Passkeys, err = s.Q.CountWebAuthnCredentials(ctx, u.ID); err != nil {
		return nil, errInternal()
	}
	if b.MFA.BackupCodesRemaining, err = s.Q.CountUnusedBackupCodes(ctx, u.ID); err != nil {
		return nil, errInternal()
	}
	if reauthAt != nil {
		until := reauthAt.Add(ReauthWindow)
		if until.After(s.now()) {
			b.ReauthValidUntil = &until
		}
	}
	return o, nil
}

type pageQuery struct {
	Before string `query:"before" maxLength:"40" doc:"Cursor from the previous page"`
	Limit  int32  `query:"limit" minimum:"1" maximum:"100" default:"25"`
}

func (s *Server) registerMe() {
	tags := []string{"account"}

	huma.Register(s.api, op("getMe", http.MethodGet, "/api/v1/me", "Current user", tags, false),
		func(ctx context.Context, _ *struct{}) (*meOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			u, err := s.Q.GetUserByID(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			return s.buildMe(ctx, u, p.SessionID, p.ReauthAt)
		})

	type patchIn struct {
		Body struct {
			Name   *string `json:"name,omitempty" maxLength:"100"`
			Locale *string `json:"locale,omitempty" enum:"en,hi"`
			Theme  *string `json:"theme,omitempty" enum:"light,dark,system"`
		}
	}
	huma.Register(s.api, op("updateMe", http.MethodPatch, "/api/v1/me", "Update profile and preferences", tags, false),
		func(ctx context.Context, in *patchIn) (*meOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			if in.Body.Name != nil {
				n, err := validate.DisplayName(*in.Body.Name)
				if err != nil {
					return nil, apiErr(http.StatusUnprocessableEntity, err.Error())
				}
				in.Body.Name = &n
			}
			u, err := s.Q.UpdateUserProfile(ctx, sqlc.UpdateUserProfileParams{ID: p.UserID, Name: in.Body.Name, Locale: in.Body.Locale, Theme: in.Body.Theme})
			if err != nil {
				return nil, errInternal()
			}
			s.Sessions.Invalidate(ctx, p.TokenHash)
			changed := map[string]any{}
			if in.Body.Name != nil {
				changed["name"] = true
			}
			if in.Body.Locale != nil {
				changed["locale"] = *in.Body.Locale
			}
			if in.Body.Theme != nil {
				changed["theme"] = *in.Body.Theme
			}
			_ = s.Audit.Write(ctx, audit.Entry{Action: "user.profile.update", TargetType: "user", TargetID: p.UserID.String(), Metadata: changed})
			return s.buildMe(ctx, u, p.SessionID, p.ReauthAt)
		})

	type pwIn struct {
		Body struct {
			CurrentPassword string `json:"current_password,omitempty" maxLength:"512"`
			NewPassword     string `json:"new_password" maxLength:"512"`
		}
	}
	huma.Register(s.api, op("changePassword", http.MethodPost, "/api/v1/me/password", "Change (or set) my password", tags, false),
		func(ctx context.Context, in *pwIn) (*emptyOutput, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			u, err := s.Q.GetUserByID(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			if u.PasswordHash != nil {
				ok, _ := s.Hasher.Verify(ctx, in.Body.CurrentPassword, *u.PasswordHash)
				if !ok {
					_ = s.Audit.Write(ctx, audit.Entry{Action: "user.password.change", Result: audit.Denied})
					return nil, apiErr(http.StatusUnauthorized, "invalid_current_password")
				}
			} else if err := s.requireReauth(p); err != nil {
				return nil, err
			}
			if err := auth.CheckPasswordPolicy(in.Body.NewPassword, u.Email); err != nil {
				return nil, apiErr(http.StatusUnprocessableEntity, err.Error())
			}
			if err := s.setPassword(ctx, u.ID, in.Body.NewPassword); err != nil {
				return nil, err
			}
			n, err := s.Sessions.RevokeOthers(ctx, u.ID, p.SessionID)
			if err != nil {
				return nil, errInternal()
			}
			s.notify(ctx, u.ID, "security", "Password changed", itoa(n)+" other session(s) were signed out.", "/settings/sessions")
			_ = s.Audit.Write(ctx, audit.Entry{Action: "user.password.change", TargetType: "user", TargetID: u.ID.String(), Metadata: map[string]any{"revoked_sessions": n}})
			return &emptyOutput{}, nil
		})

	// ----- sessions -----
	type sessionItem struct {
		ID         uuid.UUID `json:"id"`
		Current    bool      `json:"current"`
		IP         string    `json:"ip"`
		UserAgent  string    `json:"user_agent"`
		CreatedAt  time.Time `json:"created_at"`
		LastSeenAt time.Time `json:"last_seen_at"`
		ExpiresAt  time.Time `json:"expires_at"`
	}
	type sessionsOut struct {
		Body struct {
			Items []sessionItem `json:"items"`
		}
	}
	huma.Register(s.api, op("listSessions", http.MethodGet, "/api/v1/me/sessions", "List my signed-in sessions", tags, false),
		func(ctx context.Context, _ *struct{}) (*sessionsOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			rows, err := s.Q.ListActiveUserSessions(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			o := &sessionsOut{}
			o.Body.Items = make([]sessionItem, 0, len(rows))
			for _, r := range rows {
				it := sessionItem{ID: r.ID, Current: r.ID == p.SessionID, UserAgent: r.UserAgent, CreatedAt: r.CreatedAt, LastSeenAt: r.LastSeenAt, ExpiresAt: r.ExpiresAt}
				if r.Ip != nil {
					it.IP = r.Ip.String()
				}
				o.Body.Items = append(o.Body.Items, it)
			}
			return o, nil
		})

	type sessIDIn struct {
		ID uuid.UUID `path:"id"`
	}
	huma.Register(s.api, op("revokeSession", http.MethodDelete, "/api/v1/me/sessions/{id}", "Sign out one session", tags, false),
		func(ctx context.Context, in *sessIDIn) (*emptyOutput, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			h, err := s.Q.RevokeUserSession(ctx, sqlc.RevokeUserSessionParams{ID: in.ID, UserID: p.UserID})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, errNotFound()
			} else if err != nil {
				return nil, errInternal()
			}
			s.Sessions.Invalidate(ctx, h)
			if in.ID == p.SessionID {
				reqctxClearCookie(ctx)
			}
			_ = s.Audit.Write(ctx, audit.Entry{Action: "user.session.revoke", TargetType: "session", TargetID: in.ID.String()})
			return &emptyOutput{}, nil
		})

	type revokedOut struct {
		Body struct {
			Revoked int `json:"revoked"`
		}
	}
	huma.Register(s.api, op("revokeOtherSessions", http.MethodDelete, "/api/v1/me/sessions", "Sign out all other sessions", tags, false),
		func(ctx context.Context, _ *struct{}) (*revokedOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			n, err := s.Sessions.RevokeOthers(ctx, p.UserID, p.SessionID)
			if err != nil {
				return nil, errInternal()
			}
			_ = s.Audit.Write(ctx, audit.Entry{Action: "user.session.revoke_others", Metadata: map[string]any{"count": n}})
			o := &revokedOut{}
			o.Body.Revoked = n
			return o, nil
		})

	// ----- login history -----
	type loginItem struct {
		ID        uuid.UUID `json:"id"`
		At        time.Time `json:"at"`
		IP        string    `json:"ip"`
		UserAgent string    `json:"user_agent"`
		Method    string    `json:"method"`
		Result    string    `json:"result"`
	}
	type loginsOut struct {
		Body struct {
			Items      []loginItem `json:"items"`
			NextCursor string      `json:"next_cursor,omitempty"`
		}
	}
	huma.Register(s.api, op("listLoginHistory", http.MethodGet, "/api/v1/me/login-history", "My recent sign-in attempts", tags, false),
		func(ctx context.Context, in *pageQuery) (*loginsOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			var before *uuid.UUID
			if in.Before != "" {
				b, err := uuid.Parse(in.Before)
				if err != nil {
					return nil, apiErr(http.StatusUnprocessableEntity, "invalid_cursor")
				}
				before = &b
			}
			rows, err := s.Q.ListLoginEvents(ctx, sqlc.ListLoginEventsParams{UserID: p.UserID, Before: before, Lim: in.Limit})
			if err != nil {
				return nil, errInternal()
			}
			o := &loginsOut{}
			o.Body.Items = make([]loginItem, 0, len(rows))
			for _, r := range rows {
				it := loginItem{ID: r.ID, At: r.CreatedAt, UserAgent: r.UserAgent, Method: r.Method, Result: r.Result}
				if r.Ip != nil {
					it.IP = r.Ip.String()
				}
				o.Body.Items = append(o.Body.Items, it)
			}
			if len(rows) == int(in.Limit) {
				o.Body.NextCursor = rows[len(rows)-1].ID.String()
			}
			return o, nil
		})

	// ----- activity (own audit entries) -----
	type activityItem struct {
		ID         int64     `json:"id"`
		At         time.Time `json:"at"`
		Action     string    `json:"action"`
		TargetType string    `json:"target_type"`
		TargetID   string    `json:"target_id"`
		Result     string    `json:"result"`
		IP         string    `json:"ip"`
	}
	type activityOut struct {
		Body struct {
			Items      []activityItem `json:"items"`
			NextCursor string         `json:"next_cursor,omitempty"`
		}
	}
	huma.Register(s.api, op("listActivity", http.MethodGet, "/api/v1/me/activity", "My recent actions", tags, false),
		func(ctx context.Context, in *pageQuery) (*activityOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			var before *int64
			if in.Before != "" {
				var b int64
				for _, c := range in.Before {
					if c < '0' || c > '9' || b > 1e15 {
						return nil, apiErr(http.StatusUnprocessableEntity, "invalid_cursor")
					}
					b = b*10 + int64(c-'0')
				}
				before = &b
			}
			rows, err := s.Q.AuditListByActor(ctx, sqlc.AuditListByActorParams{ActorUserID: p.UserID, Before: before, Lim: in.Limit})
			if err != nil {
				return nil, errInternal()
			}
			o := &activityOut{}
			o.Body.Items = make([]activityItem, 0, len(rows))
			for _, r := range rows {
				it := activityItem{ID: r.ID, At: r.At, Action: r.Action, TargetType: r.TargetType, TargetID: r.TargetID, Result: r.Result}
				if r.ActorIp != nil {
					it.IP = r.ActorIp.String()
				}
				o.Body.Items = append(o.Body.Items, it)
			}
			if len(rows) == int(in.Limit) {
				o.Body.NextCursor = itoa(int(rows[len(rows)-1].ID))
			}
			return o, nil
		})

	// ----- notifications -----
	type notifItem struct {
		ID        uuid.UUID  `json:"id"`
		Kind      string     `json:"kind"`
		Title     string     `json:"title"`
		Body      string     `json:"body"`
		Link      string     `json:"link,omitempty"`
		ReadAt    *time.Time `json:"read_at,omitempty"`
		CreatedAt time.Time  `json:"created_at"`
	}
	type notifsOut struct {
		Body struct {
			Items  []notifItem `json:"items"`
			Unread int64       `json:"unread"`
		}
	}
	huma.Register(s.api, op("listNotifications", http.MethodGet, "/api/v1/me/notifications", "My notifications", tags, false),
		func(ctx context.Context, _ *struct{}) (*notifsOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			rows, err := s.Q.ListNotifications(ctx, sqlc.ListNotificationsParams{UserID: p.UserID, Limit: 30})
			if err != nil {
				return nil, errInternal()
			}
			unread, err := s.Q.CountUnreadNotifications(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			o := &notifsOut{}
			o.Body.Unread = unread
			o.Body.Items = make([]notifItem, 0, len(rows))
			for _, r := range rows {
				it := notifItem{ID: r.ID, Kind: r.Kind, Title: r.Title, Body: r.Body, ReadAt: r.ReadAt, CreatedAt: r.CreatedAt}
				if r.Link != nil {
					it.Link = *r.Link
				}
				o.Body.Items = append(o.Body.Items, it)
			}
			return o, nil
		})

	type readIn struct {
		Body struct {
			IDs []uuid.UUID `json:"ids,omitempty" maxItems:"100"`
			All bool        `json:"all,omitempty"`
		}
	}
	huma.Register(s.api, op("markNotificationsRead", http.MethodPost, "/api/v1/me/notifications/read", "Mark notifications as read", tags, false),
		func(ctx context.Context, in *readIn) (*emptyOutput, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			if in.Body.All {
				err = s.Q.MarkAllNotificationsRead(ctx, p.UserID)
			} else if len(in.Body.IDs) > 0 {
				err = s.Q.MarkNotificationsRead(ctx, sqlc.MarkNotificationsReadParams{UserID: p.UserID, Ids: in.Body.IDs})
			}
			if err != nil {
				return nil, errInternal()
			}
			return &emptyOutput{}, nil
		})
}
