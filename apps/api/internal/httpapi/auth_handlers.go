package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/auth"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

// ---------- shared types ----------

type csrfBody struct {
	CSRFToken string `json:"csrf_token" doc:"Send as X-CSRF-Token on every state-changing request."`
}

type csrfOutput struct{ Body csrfBody }

type sessionBody struct {
	Status    string   `json:"status" enum:"ok,mfa_required"`
	Methods   []string `json:"methods,omitempty" doc:"Second-factor methods available when status is mfa_required." enum:"totp,passkey,backup_code"`
	CSRFToken string   `json:"csrf_token"`
}

type sessionOutput struct{ Body sessionBody }

type emptyOutput struct{}

type codeInput struct {
	Body struct {
		Code string `json:"code" minLength:"1" maxLength:"32"`
	}
}

const (
	loginMethodPassword = "password"
	loginMethodTOTP     = "totp"
	loginMethodBackup   = "backup_code"
	loginMethodPasskey  = "passkey"
)

func (s *Server) loginEvent(ctx context.Context, userID *uuid.UUID, email, method, result string) {
	info := reqctx.From(ctx)
	if err := s.Q.InsertLoginEvent(context.WithoutCancel(ctx), sqlc.InsertLoginEventParams{
		UserID: userID, EmailAttempted: email, Ip: info.IPPtr(), UserAgent: info.UserAgent, Method: method, Result: result,
	}); err != nil {
		s.Log.Error("login_event.insert", "err", err)
	}
}

// mfaMethods lists the second factors a user has enrolled.
func (s *Server) mfaMethods(ctx context.Context, userID uuid.UUID) ([]string, error) {
	var m []string
	t, err := s.Q.GetTOTP(ctx, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if err == nil && t.ConfirmedAt != nil {
		m = append(m, loginMethodTOTP)
	}
	n, err := s.Q.CountWebAuthnCredentials(ctx, userID)
	if err != nil {
		return nil, err
	}
	if n > 0 {
		m = append(m, loginMethodPasskey)
	}
	if len(m) > 0 {
		b, err := s.Q.CountUnusedBackupCodes(ctx, userID)
		if err != nil {
			return nil, err
		}
		if b > 0 {
			m = append(m, loginMethodBackup)
		}
	}
	return m, nil
}

// startSession rotates: any current session is revoked and a new token issued.
func (s *Server) startSession(ctx context.Context, userID uuid.UUID, state string, reauthed bool) (string, error) {
	info := reqctx.From(ctx)
	if info.Principal != nil {
		if err := s.Sessions.Revoke(ctx, info.Principal.SessionID); err != nil {
			return "", err
		}
		info.Principal = nil
	}
	token, _, err := s.Sessions.Create(ctx, userID, state, reauthed)
	if err != nil {
		return "", err
	}
	info.SetCookie(auth.Cookie(token))
	return auth.NewCSRFToken(s.csrfKey, auth.HashToken(token)), nil
}

// completeLogin finishes a successful authentication.
func (s *Server) completeLogin(ctx context.Context, u uuid.UUID, email, method string) (*sessionOutput, error) {
	if err := s.Q.ResetLoginFailures(ctx, u); err != nil {
		return nil, errInternal()
	}
	csrf, err := s.startSession(ctx, u, reqctx.StateActive, true)
	if err != nil {
		return nil, errInternal()
	}
	s.loginEvent(ctx, &u, email, method, "success")
	_ = s.Audit.Write(ctx, audit.Entry{Action: "auth.login", TargetType: "user", TargetID: u.String(), ActorUserID: &u, Metadata: map[string]any{"method": method}})
	return &sessionOutput{Body: sessionBody{Status: "ok", CSRFToken: csrf}}, nil
}

var errInvalidCredentials = func() error { return apiErr(http.StatusUnauthorized, "invalid_credentials") }

// ---------- handlers ----------

func (s *Server) registerHealth() {
	type healthOut struct {
		Body struct {
			Status string `json:"status"`
		}
	}
	huma.Register(s.api, op("healthz", http.MethodGet, "/api/v1/healthz", "Liveness", []string{"health"}, true),
		func(context.Context, *struct{}) (*healthOut, error) {
			o := &healthOut{}
			o.Body.Status = "ok"
			return o, nil
		})

	type readyOut struct {
		Body struct {
			Database bool `json:"database"`
			Redis    bool `json:"redis"`
			Agent    bool `json:"agent"`
		}
	}
	huma.Register(s.api, op("readyz", http.MethodGet, "/api/v1/readyz", "Readiness (loopback only)", []string{"health"}, true),
		func(ctx context.Context, _ *struct{}) (*readyOut, error) {
			if !reqctx.From(ctx).IP.IsLoopback() {
				return nil, errNotFound()
			}
			o := &readyOut{}
			o.Body.Database = s.Pool.Ping(ctx) == nil
			o.Body.Redis = s.Redis.Ping(ctx).Err() == nil
			_, err := s.Agent.SystemInfo(ctx)
			o.Body.Agent = err == nil
			if !o.Body.Database || !o.Body.Redis {
				return nil, apiErr(http.StatusServiceUnavailable, "not_ready")
			}
			return o, nil
		})
}

func (s *Server) registerAuth() {
	tags := []string{"auth"}

	huma.Register(s.api, op("getCsrfToken", http.MethodGet, "/api/v1/auth/csrf", "Get a CSRF token for the current session", tags, true),
		func(ctx context.Context, _ *struct{}) (*csrfOutput, error) {
			return &csrfOutput{Body: csrfBody{CSRFToken: auth.NewCSRFToken(s.csrfKey, s.csrfBinding(reqctx.From(ctx).Principal))}}, nil
		})

	type loginInput struct {
		Body struct {
			Email    string `json:"email" maxLength:"254"`
			Password string `json:"password" minLength:"1" maxLength:"512"`
		}
	}
	huma.Register(s.api, op("login", http.MethodPost, "/api/v1/auth/login", "Sign in with email and password", tags, true),
		func(ctx context.Context, in *loginInput) (*sessionOutput, error) {
			info := reqctx.From(ctx)
			email, verr := validate.Email(in.Body.Email)
			if verr != nil {
				email = in.Body.Email
				if len(email) > 254 {
					email = email[:254]
				}
			}
			if err := s.limit(ctx, ratelimit.LoginPerIP, info.IP.String()); err != nil {
				s.loginEvent(ctx, nil, email, loginMethodPassword, "rate_limited")
				return nil, err
			}
			if err := s.limit(ctx, ratelimit.LoginPerAccount, email); err != nil {
				s.loginEvent(ctx, nil, email, loginMethodPassword, "rate_limited")
				return nil, err
			}
			if verr != nil {
				s.Hasher.VerifyDummy(ctx, in.Body.Password)
				s.loginEvent(ctx, nil, email, loginMethodPassword, "bad_credentials")
				return nil, errInvalidCredentials()
			}

			u, err := s.Q.GetUserByEmail(ctx, email)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && u.PasswordHash == nil) {
				s.Hasher.VerifyDummy(ctx, in.Body.Password)
				var uid *uuid.UUID
				if err == nil {
					uid = &u.ID
				}
				s.loginEvent(ctx, uid, email, loginMethodPassword, "bad_credentials")
				return nil, errInvalidCredentials()
			}
			if err != nil {
				return nil, errInternal()
			}
			ok, err := s.Hasher.Verify(ctx, in.Body.Password, *u.PasswordHash)
			if err != nil {
				// The check itself failed (client went away, server busy). That says
				// nothing about the password, so it must not count towards a lockout.
				if !errors.Is(err, context.Canceled) {
					s.Log.Error("password.verify", "user_id", u.ID, "err", err)
				}
				return nil, apiErr(http.StatusServiceUnavailable, "unavailable")
			}
			locked := u.LockedUntil != nil && u.LockedUntil.After(s.now())
			switch {
			case locked:
				s.loginEvent(ctx, &u.ID, email, loginMethodPassword, "locked")
				return nil, errInvalidCredentials()
			case !ok:
				if _, err := s.Q.RecordLoginFailure(ctx, u.ID); err != nil {
					s.Log.Error("login.failure.record", "err", err)
				}
				s.loginEvent(ctx, &u.ID, email, loginMethodPassword, "bad_credentials")
				_ = s.Audit.Write(ctx, audit.Entry{Action: "auth.login", TargetType: "user", TargetID: u.ID.String(), ActorUserID: &u.ID, Result: audit.Denied, Metadata: map[string]any{"reason": "bad_password"}})
				return nil, errInvalidCredentials()
			case u.Status != "active":
				s.loginEvent(ctx, &u.ID, email, loginMethodPassword, "disabled")
				return nil, errInvalidCredentials()
			}
			_ = s.Limiter.Reset(ctx, ratelimit.LoginPerAccount, email)

			if auth.NeedsRehash(*u.PasswordHash) {
				if h, err := s.Hasher.Hash(ctx, in.Body.Password); err == nil {
					_ = s.Q.SetUserPassword(ctx, sqlc.SetUserPasswordParams{ID: u.ID, PasswordHash: &h})
				}
			}

			methods, err := s.mfaMethods(ctx, u.ID)
			if err != nil {
				return nil, errInternal()
			}
			if len(methods) == 0 {
				return s.completeLogin(ctx, u.ID, email, loginMethodPassword)
			}
			csrf, err := s.startSession(ctx, u.ID, reqctx.StateMFAPending, false)
			if err != nil {
				return nil, errInternal()
			}
			s.loginEvent(ctx, &u.ID, email, loginMethodPassword, "mfa_required")
			return &sessionOutput{Body: sessionBody{Status: "mfa_required", Methods: methods, CSRFToken: csrf}}, nil
		})

	type mfaOut struct {
		Body struct {
			Methods []string `json:"methods" enum:"totp,passkey,backup_code"`
		}
	}
	huma.Register(s.api, op("getPendingMfa", http.MethodGet, "/api/v1/auth/mfa", "Second-factor methods for a pending sign-in", tags, false),
		func(ctx context.Context, _ *struct{}) (*mfaOut, error) {
			p := reqctx.From(ctx).Principal
			if p == nil || p.State != reqctx.StateMFAPending {
				return nil, errUnauthorized()
			}
			m, err := s.mfaMethods(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			o := &mfaOut{}
			o.Body.Methods = m
			return o, nil
		})

	huma.Register(s.api, op("loginTotp", http.MethodPost, "/api/v1/auth/login/totp", "Complete sign-in with an authenticator code", tags, false),
		func(ctx context.Context, in *codeInput) (*sessionOutput, error) {
			p, err := s.pendingWithBudget(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.checkTOTP(ctx, p.UserID, in.Body.Code); err != nil {
				s.mfaFailure(ctx, p, loginMethodTOTP)
				return nil, err
			}
			return s.completeLogin(ctx, p.UserID, p.Email, loginMethodTOTP)
		})

	huma.Register(s.api, op("loginBackupCode", http.MethodPost, "/api/v1/auth/login/backup-code", "Complete sign-in with a backup code", tags, false),
		func(ctx context.Context, in *codeInput) (*sessionOutput, error) {
			p, err := s.pendingWithBudget(ctx)
			if err != nil {
				return nil, err
			}
			norm, err := auth.NormalizeBackupCode(in.Body.Code)
			var n int64
			if err == nil {
				n, err = s.Q.ConsumeBackupCode(ctx, sqlc.ConsumeBackupCodeParams{UserID: p.UserID, CodeHash: auth.HashBackupCode(s.backupKey, norm)})
				if err != nil {
					return nil, errInternal()
				}
			}
			if n != 1 {
				s.mfaFailure(ctx, p, loginMethodBackup)
				return nil, apiErr(http.StatusUnauthorized, "invalid_code")
			}
			left, _ := s.Q.CountUnusedBackupCodes(ctx, p.UserID)
			s.notify(ctx, p.UserID, "security", "A backup code was used to sign in", itoa(int(left))+" backup codes remaining.", "/settings/security")
			return s.completeLogin(ctx, p.UserID, p.Email, loginMethodBackup)
		})

	type reauthInput struct {
		Body struct {
			Password string `json:"password,omitempty" maxLength:"512"`
			Code     string `json:"code,omitempty" maxLength:"16" doc:"Authenticator app code"`
		}
	}
	huma.Register(s.api, op("reauth", http.MethodPost, "/api/v1/auth/reauth", "Confirm identity before a sensitive change", tags, false),
		func(ctx context.Context, in *reauthInput) (*emptyOutput, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.limit(ctx, ratelimit.ReauthPerSess, p.SessionID.String()); err != nil {
				return nil, err
			}
			switch {
			case in.Body.Password != "":
				u, err := s.Q.GetUserByID(ctx, p.UserID)
				if err != nil {
					return nil, errInternal()
				}
				if u.PasswordHash == nil {
					return nil, apiErr(http.StatusUnprocessableEntity, "no_password")
				}
				if ok, _ := s.Hasher.Verify(ctx, in.Body.Password, *u.PasswordHash); !ok {
					_ = s.Audit.Write(ctx, audit.Entry{Action: "auth.reauth", Result: audit.Denied, Metadata: map[string]any{"method": "password"}})
					return nil, errInvalidCredentials()
				}
			case in.Body.Code != "":
				if err := s.checkTOTP(ctx, p.UserID, in.Body.Code); err != nil {
					_ = s.Audit.Write(ctx, audit.Entry{Action: "auth.reauth", Result: audit.Denied, Metadata: map[string]any{"method": "totp"}})
					return nil, err
				}
			default:
				return nil, apiErr(http.StatusUnprocessableEntity, "reauth_method_required")
			}
			if err := s.Sessions.MarkReauth(ctx, p); err != nil {
				return nil, errInternal()
			}
			_ = s.Audit.Write(ctx, audit.Entry{Action: "auth.reauth"})
			return &emptyOutput{}, nil
		})

	logout := op("logout", http.MethodPost, "/api/v1/auth/logout", "Sign out of this session", tags, true)
	huma.Register(s.api, logout, func(ctx context.Context, _ *struct{}) (*csrfOutput, error) {
		info := reqctx.From(ctx)
		if p := info.Principal; p != nil {
			if err := s.Sessions.Revoke(ctx, p.SessionID); err != nil {
				return nil, errInternal()
			}
			_ = s.Audit.Write(ctx, audit.Entry{Action: "auth.logout", TargetType: "session", TargetID: p.SessionID.String()})
			info.Principal = nil
		}
		info.SetCookie(auth.ClearCookie())
		return &csrfOutput{Body: csrfBody{CSRFToken: auth.NewCSRFToken(s.csrfKey, auth.AnonBinding)}}, nil
	})

	type forgotInput struct {
		Body struct {
			Email string `json:"email" maxLength:"254"`
		}
	}
	forgot := op("forgotPassword", http.MethodPost, "/api/v1/auth/password/forgot", "Email a password reset link", tags, true)
	forgot.DefaultStatus = http.StatusAccepted
	huma.Register(s.api, forgot, func(ctx context.Context, in *forgotInput) (*emptyOutput, error) {
		info := reqctx.From(ctx)
		if err := s.limit(ctx, ratelimit.ResetPerIP, info.IP.String()); err != nil {
			return nil, err
		}
		email, err := validate.Email(in.Body.Email)
		if err != nil {
			// Same response as for unknown accounts, so this endpoint reveals nothing.
			return &emptyOutput{}, nil //nolint:nilerr // deliberate: no account enumeration
		}
		if err := s.limit(ctx, ratelimit.ResetPerEmail, email); err != nil {
			return &emptyOutput{}, nil //nolint:nilerr // deliberate: no account enumeration
		}
		u, err := s.Q.GetUserByEmail(ctx, email)
		if err == nil && u.Status == "active" {
			if err := s.Jobs.EnqueuePasswordReset(ctx, u.ID); err != nil {
				s.Log.Error("password_reset.enqueue", "err", err)
			}
			_ = s.Audit.Write(ctx, audit.Entry{Action: "auth.password.forgot", TargetType: "user", TargetID: u.ID.String(), ActorUserID: &u.ID})
		}
		return &emptyOutput{}, nil
	})

	type resetInput struct {
		Body struct {
			Token       string `json:"token" maxLength:"64"`
			NewPassword string `json:"new_password" maxLength:"512"`
		}
	}
	huma.Register(s.api, op("resetPassword", http.MethodPost, "/api/v1/auth/password/reset", "Set a new password with a reset link", tags, true),
		func(ctx context.Context, in *resetInput) (*emptyOutput, error) {
			info := reqctx.From(ctx)
			if err := s.limit(ctx, ratelimit.ResetPerIP, info.IP.String()); err != nil {
				return nil, err
			}
			invalid := apiErr(http.StatusBadRequest, "invalid_token")
			if !auth.ValidTokenFormat(in.Body.Token) {
				return nil, invalid
			}
			hash := auth.HashToken(in.Body.Token)
			uid, err := s.Q.PeekPasswordResetToken(ctx, hash)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, invalid
			} else if err != nil {
				return nil, errInternal()
			}
			u, err := s.Q.GetUserByID(ctx, uid)
			if err != nil || u.Status != "active" {
				return nil, invalid
			}
			if err := auth.CheckPasswordPolicy(in.Body.NewPassword, u.Email); err != nil {
				return nil, apiErr(http.StatusUnprocessableEntity, err.Error())
			}
			if _, err := s.Q.ConsumePasswordResetToken(ctx, hash); err != nil {
				return nil, invalid // lost a race with another use of the same link
			}
			if err := s.setPassword(ctx, u.ID, in.Body.NewPassword); err != nil {
				return nil, err
			}
			_ = s.Q.InvalidatePasswordResetTokens(ctx, u.ID)
			if err := s.Sessions.RevokeAllForUser(ctx, u.ID); err != nil {
				return nil, errInternal()
			}
			s.notify(ctx, u.ID, "security", "Your password was reset", "All other sessions were signed out.", "/settings/sessions")
			_ = s.Audit.Write(ctx, audit.Entry{Action: "auth.password.reset", TargetType: "user", TargetID: u.ID.String(), ActorUserID: &u.ID})
			return &emptyOutput{}, nil
		})
}

// pendingWithBudget returns the mfa_pending principal, spending one attempt
// from its budget; when the budget is gone the pending session is destroyed.
func (s *Server) pendingWithBudget(ctx context.Context) (*reqctx.Principal, error) {
	info := reqctx.From(ctx)
	p := info.Principal
	if p == nil || p.State != reqctx.StateMFAPending {
		return nil, errUnauthorized()
	}
	if err := s.limit(ctx, ratelimit.MFAPerSession, p.SessionID.String()); err != nil {
		_ = s.Sessions.Revoke(ctx, p.SessionID)
		info.SetCookie(auth.ClearCookie())
		s.loginEvent(ctx, &p.UserID, p.Email, loginMethodTOTP, "rate_limited")
		return nil, err
	}
	return p, nil
}

func (s *Server) mfaFailure(ctx context.Context, p *reqctx.Principal, method string) {
	_, _ = s.Q.RecordLoginFailure(ctx, p.UserID)
	s.loginEvent(ctx, &p.UserID, p.Email, method, "bad_mfa")
	_ = s.Audit.Write(ctx, audit.Entry{Action: "auth.mfa", Result: audit.Denied, ActorUserID: &p.UserID, Metadata: map[string]any{"method": method}})
}

// checkTOTP verifies a code for a user with a confirmed authenticator,
// consuming its time step so it cannot be replayed.
func (s *Server) checkTOTP(ctx context.Context, userID uuid.UUID, code string) error {
	invalid := apiErr(http.StatusUnauthorized, "invalid_code")
	row, err := s.Q.GetTOTP(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.ConfirmedAt == nil) {
		return invalid
	} else if err != nil {
		return errInternal()
	}
	secret, err := s.Keys.Open(row.SecretEnc, totpAAD(userID))
	if err != nil {
		s.Log.Error("totp.decrypt", "user_id", userID, "err", err)
		return errInternal()
	}
	step, err := auth.MatchTOTP(string(secret), code, s.now())
	if err != nil {
		return invalid
	}
	n, err := s.Q.ConsumeTOTPStep(ctx, sqlc.ConsumeTOTPStepParams{UserID: userID, LastUsedStep: &step})
	if err != nil {
		return errInternal()
	}
	if n != 1 {
		return invalid // replay of an already-used code
	}
	return nil
}

func totpAAD(userID uuid.UUID) string { return "user_totp:" + userID.String() }

func (s *Server) setPassword(ctx context.Context, userID uuid.UUID, password string) error {
	h, err := s.Hasher.Hash(ctx, password)
	if err != nil {
		return errInternal()
	}
	if err := s.Q.SetUserPassword(ctx, sqlc.SetUserPasswordParams{ID: userID, PasswordHash: &h}); err != nil {
		return errInternal()
	}
	return nil
}

func (s *Server) notify(ctx context.Context, userID uuid.UUID, kind, title, body, link string) {
	var l *string
	if link != "" {
		l = &link
	}
	if err := s.Q.CreateNotification(context.WithoutCancel(ctx), sqlc.CreateNotificationParams{UserID: userID, Kind: kind, Title: title, Body: body, Link: l}); err != nil {
		s.Log.Error("notification.create", "err", err)
	}
}
