package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/auth"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

const ceremonyTTL = 5 * time.Minute

// waUser adapts a user row to webauthn.User.
type waUser struct {
	u     sqlc.User
	creds []webauthn.Credential
	rows  []sqlc.WebauthnCredential
}

func (w *waUser) WebAuthnID() []byte                         { return w.u.ID[:] }
func (w *waUser) WebAuthnName() string                       { return w.u.Email }
func (w *waUser) WebAuthnDisplayName() string                { return w.u.Name }
func (w *waUser) WebAuthnCredentials() []webauthn.Credential { return w.creds }

func (s *Server) loadWAUser(ctx context.Context, id uuid.UUID) (*waUser, error) {
	u, err := s.Q.GetUserByID(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := s.Q.ListWebAuthnCredentials(ctx, id)
	if err != nil {
		return nil, err
	}
	w := &waUser{u: u, rows: rows}
	for _, r := range rows {
		var c webauthn.Credential
		if err := json.Unmarshal(r.Credential, &c); err != nil {
			return nil, err
		}
		w.creds = append(w.creds, c)
	}
	return w, nil
}

// Ceremony state lives in Redis for 5 minutes and is consumed exactly once.
func (s *Server) saveCeremony(ctx context.Context, key string, sd *webauthn.SessionData) error {
	b, err := json.Marshal(sd)
	if err != nil {
		return err
	}
	return s.Redis.Set(ctx, key, b, ceremonyTTL).Err()
}

func (s *Server) takeCeremony(ctx context.Context, key string) (*webauthn.SessionData, error) {
	b, err := s.Redis.GetDel(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, apiErr(http.StatusBadRequest, "ceremony_expired")
	} else if err != nil {
		return nil, errInternal()
	}
	var sd webauthn.SessionData
	if err := json.Unmarshal(b, &sd); err != nil {
		return nil, errInternal()
	}
	return &sd, nil
}

func reencode(v map[string]any) ([]byte, error) { return json.Marshal(v) }

type passkeyOptionsOut struct {
	Body struct {
		CeremonyID string         `json:"ceremony_id"`
		PublicKey  map[string]any `json:"public_key" doc:"PublicKeyCredentialRequestOptions/CreationOptions for navigator.credentials"`
	}
}

func toMap(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(b, &m)
}

type passkeyVerifyIn struct {
	Body struct {
		CeremonyID string         `json:"ceremony_id" maxLength:"64"`
		Credential map[string]any `json:"credential" doc:"PublicKeyCredential JSON from the browser"`
	}
}

func (s *Server) registerPasskeys() {
	tags := []string{"security"}

	// ----- sign in (passwordless, or as the second factor of a pending session) -----
	huma.Register(s.api, op("passkeyLoginOptions", http.MethodPost, "/api/v1/auth/passkey/login/options", "Begin passkey sign-in", []string{"auth"}, true),
		func(ctx context.Context, _ *struct{}) (*passkeyOptionsOut, error) {
			info := reqctx.From(ctx)
			if err := s.limit(ctx, ratelimit.PasskeyPerIP, info.IP.String()); err != nil {
				return nil, err
			}
			uv := webauthn.WithUserVerification(protocol.VerificationRequired)
			var assertion *protocol.CredentialAssertion
			var sd *webauthn.SessionData
			var err error
			if p := info.Principal; p != nil && p.State == reqctx.StateMFAPending {
				w, lerr := s.loadWAUser(ctx, p.UserID)
				if lerr != nil {
					return nil, errInternal()
				}
				if len(w.creds) == 0 {
					return nil, apiErr(http.StatusConflict, "no_passkeys")
				}
				assertion, sd, err = s.wa.BeginLogin(w, uv)
			} else {
				assertion, sd, err = s.wa.BeginDiscoverableLogin(uv)
			}
			if err != nil {
				return nil, errInternal()
			}
			id := auth.NewToken()
			if err := s.saveCeremony(ctx, "wa:login:"+id, sd); err != nil {
				return nil, errInternal()
			}
			o := &passkeyOptionsOut{}
			o.Body.CeremonyID = id
			if o.Body.PublicKey, err = toMap(assertion.Response); err != nil {
				return nil, errInternal()
			}
			return o, nil
		})

	huma.Register(s.api, op("passkeyLoginVerify", http.MethodPost, "/api/v1/auth/passkey/login/verify", "Finish passkey sign-in", []string{"auth"}, true),
		func(ctx context.Context, in *passkeyVerifyIn) (*sessionOutput, error) {
			info := reqctx.From(ctx)
			if err := s.limit(ctx, ratelimit.PasskeyPerIP, info.IP.String()); err != nil {
				return nil, err
			}
			if !auth.ValidTokenFormat(in.Body.CeremonyID) {
				return nil, apiErr(http.StatusBadRequest, "ceremony_expired")
			}
			sd, err := s.takeCeremony(ctx, "wa:login:"+in.Body.CeremonyID)
			if err != nil {
				return nil, err
			}
			raw, err := reencode(in.Body.Credential)
			if err != nil {
				return nil, apiErr(http.StatusBadRequest, "invalid_credential")
			}
			parsed, err := protocol.ParseCredentialRequestResponseBytes(raw)
			if err != nil {
				return nil, apiErr(http.StatusBadRequest, "invalid_credential")
			}
			rejected := func(uid *uuid.UUID) error {
				s.loginEvent(ctx, uid, "", loginMethodPasskey, "bad_credentials")
				return apiErr(http.StatusUnauthorized, "invalid_credential")
			}

			var user *waUser
			var cred *webauthn.Credential
			if p := info.Principal; p != nil && p.State == reqctx.StateMFAPending {
				if user, err = s.loadWAUser(ctx, p.UserID); err != nil {
					return nil, errInternal()
				}
				if cred, err = s.wa.ValidateLogin(user, *sd, parsed); err != nil {
					return nil, rejected(&p.UserID)
				}
			} else {
				handler := func(rawID, userHandle []byte) (webauthn.User, error) {
					row, err := s.Q.GetWebAuthnCredentialByCredentialID(ctx, rawID)
					if err != nil {
						return nil, err
					}
					if !bytes.Equal(userHandle, row.UserID[:]) {
						return nil, errors.New("user handle mismatch")
					}
					w, err := s.loadWAUser(ctx, row.UserID)
					if err != nil {
						return nil, err
					}
					user = w
					return w, nil
				}
				if _, cred, err = s.wa.ValidatePasskeyLogin(handler, *sd, parsed); err != nil {
					return nil, rejected(nil)
				}
			}
			if user.u.Status != "active" || (user.u.LockedUntil != nil && user.u.LockedUntil.After(s.now())) {
				return nil, rejected(&user.u.ID)
			}
			if cred.Authenticator.CloneWarning {
				_ = s.Audit.Write(ctx, audit.Entry{Action: "auth.passkey.clone_warning", ActorUserID: &user.u.ID, Result: audit.Denied})
				return nil, rejected(&user.u.ID)
			}
			if err := s.storeCredentialUse(ctx, user, cred); err != nil {
				return nil, errInternal()
			}
			return s.completeLogin(ctx, user.u.ID, user.u.Email, loginMethodPasskey)
		})

	// ----- step-up re-authentication with a passkey -----
	huma.Register(s.api, op("passkeyReauthOptions", http.MethodPost, "/api/v1/auth/reauth/passkey/options", "Begin passkey re-authentication", []string{"auth"}, false),
		func(ctx context.Context, _ *struct{}) (*passkeyOptionsOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.limit(ctx, ratelimit.ReauthPerSess, p.SessionID.String()); err != nil {
				return nil, err
			}
			w, err := s.loadWAUser(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			if len(w.creds) == 0 {
				return nil, apiErr(http.StatusConflict, "no_passkeys")
			}
			assertion, sd, err := s.wa.BeginLogin(w, webauthn.WithUserVerification(protocol.VerificationRequired))
			if err != nil {
				return nil, errInternal()
			}
			if err := s.saveCeremony(ctx, "wa:reauth:"+p.SessionID.String(), sd); err != nil {
				return nil, errInternal()
			}
			o := &passkeyOptionsOut{}
			o.Body.CeremonyID = p.SessionID.String()
			if o.Body.PublicKey, err = toMap(assertion.Response); err != nil {
				return nil, errInternal()
			}
			return o, nil
		})

	huma.Register(s.api, op("passkeyReauthVerify", http.MethodPost, "/api/v1/auth/reauth/passkey/verify", "Finish passkey re-authentication", []string{"auth"}, false),
		func(ctx context.Context, in *passkeyVerifyIn) (*emptyOutput, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			sd, err := s.takeCeremony(ctx, "wa:reauth:"+p.SessionID.String())
			if err != nil {
				return nil, err
			}
			raw, _ := reencode(in.Body.Credential)
			parsed, err := protocol.ParseCredentialRequestResponseBytes(raw)
			if err != nil {
				return nil, apiErr(http.StatusBadRequest, "invalid_credential")
			}
			w, err := s.loadWAUser(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			cred, err := s.wa.ValidateLogin(w, *sd, parsed)
			if err != nil || cred.Authenticator.CloneWarning {
				_ = s.Audit.Write(ctx, audit.Entry{Action: "auth.reauth", Result: audit.Denied, Metadata: map[string]any{"method": "passkey"}})
				return nil, apiErr(http.StatusUnauthorized, "invalid_credential")
			}
			if err := s.storeCredentialUse(ctx, w, cred); err != nil {
				return nil, errInternal()
			}
			if err := s.Sessions.MarkReauth(ctx, p); err != nil {
				return nil, errInternal()
			}
			_ = s.Audit.Write(ctx, audit.Entry{Action: "auth.reauth", Metadata: map[string]any{"method": "passkey"}})
			return &emptyOutput{}, nil
		})

	// ----- manage passkeys -----
	type passkeyItem struct {
		ID         uuid.UUID  `json:"id"`
		Name       string     `json:"name"`
		Synced     bool       `json:"synced" doc:"True for passkeys synced across devices by the platform."`
		CreatedAt  time.Time  `json:"created_at"`
		LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	}
	type listOut struct {
		Body struct {
			Items []passkeyItem `json:"items"`
		}
	}
	huma.Register(s.api, op("listPasskeys", http.MethodGet, "/api/v1/me/passkeys", "List my passkeys", tags, false),
		func(ctx context.Context, _ *struct{}) (*listOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			rows, err := s.Q.ListWebAuthnCredentials(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			o := &listOut{}
			o.Body.Items = make([]passkeyItem, 0, len(rows))
			for _, r := range rows {
				o.Body.Items = append(o.Body.Items, passkeyItem{ID: r.ID, Name: r.Name, Synced: r.BackupState, CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt})
			}
			return o, nil
		})

	huma.Register(s.api, op("passkeyRegisterOptions", http.MethodPost, "/api/v1/me/passkeys/register/options", "Begin adding a passkey", tags, false),
		func(ctx context.Context, _ *struct{}) (*passkeyOptionsOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.requireReauth(p); err != nil {
				return nil, err
			}
			w, err := s.loadWAUser(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			if len(w.creds) >= 10 {
				return nil, apiErr(http.StatusConflict, "too_many_passkeys")
			}
			exclude := make([]protocol.CredentialDescriptor, 0, len(w.creds))
			for i := range w.creds {
				exclude = append(exclude, w.creds[i].Descriptor())
			}
			creation, sd, err := s.wa.BeginRegistration(w,
				webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
				webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
					ResidentKey:      protocol.ResidentKeyRequirementRequired,
					UserVerification: protocol.VerificationRequired,
				}),
				webauthn.WithExclusions(exclude),
			)
			if err != nil {
				return nil, errInternal()
			}
			if err := s.saveCeremony(ctx, "wa:reg:"+p.SessionID.String(), sd); err != nil {
				return nil, errInternal()
			}
			o := &passkeyOptionsOut{}
			o.Body.CeremonyID = p.SessionID.String()
			if o.Body.PublicKey, err = toMap(creation.Response); err != nil {
				return nil, errInternal()
			}
			return o, nil
		})

	type registerIn struct {
		Body struct {
			Name       string         `json:"name" minLength:"1" maxLength:"64"`
			Credential map[string]any `json:"credential"`
		}
	}
	type registerOut struct{ Body passkeyItem }
	huma.Register(s.api, op("passkeyRegisterVerify", http.MethodPost, "/api/v1/me/passkeys/register/verify", "Finish adding a passkey", tags, false),
		func(ctx context.Context, in *registerIn) (*registerOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.requireReauth(p); err != nil {
				return nil, err
			}
			name, err := validate.Label(in.Body.Name)
			if err != nil {
				return nil, apiErr(http.StatusUnprocessableEntity, err.Error())
			}
			sd, err := s.takeCeremony(ctx, "wa:reg:"+p.SessionID.String())
			if err != nil {
				return nil, err
			}
			raw, _ := reencode(in.Body.Credential)
			parsed, err := protocol.ParseCredentialCreationResponseBytes(raw)
			if err != nil {
				return nil, apiErr(http.StatusBadRequest, "invalid_credential")
			}
			w, err := s.loadWAUser(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			cred, err := s.wa.CreateCredential(w, *sd, parsed)
			if err != nil {
				return nil, apiErr(http.StatusBadRequest, "invalid_credential")
			}
			blob, err := json.Marshal(cred)
			if err != nil {
				return nil, errInternal()
			}
			row, err := s.Q.InsertWebAuthnCredential(ctx, sqlc.InsertWebAuthnCredentialParams{
				UserID: p.UserID, CredentialID: cred.ID, Credential: blob, Aaguid: cred.Authenticator.AAGUID,
				BackupEligible: cred.Flags.BackupEligible, BackupState: cred.Flags.BackupState, Name: name,
			})
			if err != nil {
				return nil, apiErr(http.StatusConflict, "passkey_exists")
			}
			s.notify(ctx, p.UserID, "security", "Passkey added", "“"+name+"” can now sign in to your account.", "/settings/security")
			_ = s.Audit.Write(ctx, audit.Entry{Action: "user.passkey.add", TargetType: "passkey", TargetID: row.ID.String(), Metadata: map[string]any{"name": name}})
			return &registerOut{Body: passkeyItem{ID: row.ID, Name: row.Name, Synced: row.BackupState, CreatedAt: row.CreatedAt}}, nil
		})

	type idPath struct {
		ID uuid.UUID `path:"id"`
	}
	// Path params must be named exported fields: Huma ignores embedded unexported structs.
	type renameIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Name string `json:"name" minLength:"1" maxLength:"64"`
		}
	}
	huma.Register(s.api, op("renamePasskey", http.MethodPatch, "/api/v1/me/passkeys/{id}", "Rename a passkey", tags, false),
		func(ctx context.Context, in *renameIn) (*emptyOutput, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			name, err := validate.Label(in.Body.Name)
			if err != nil {
				return nil, apiErr(http.StatusUnprocessableEntity, err.Error())
			}
			n, err := s.Q.RenameWebAuthnCredential(ctx, sqlc.RenameWebAuthnCredentialParams{ID: in.ID, UserID: p.UserID, Name: name})
			if err != nil {
				return nil, errInternal()
			}
			if n == 0 {
				return nil, errNotFound()
			}
			_ = s.Audit.Write(ctx, audit.Entry{Action: "user.passkey.rename", TargetType: "passkey", TargetID: in.ID.String()})
			return &emptyOutput{}, nil
		})

	huma.Register(s.api, op("deletePasskey", http.MethodDelete, "/api/v1/me/passkeys/{id}", "Remove a passkey", tags, false),
		func(ctx context.Context, in *idPath) (*emptyOutput, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.requireReauth(p); err != nil {
				return nil, err
			}
			u, err := s.Q.GetUserByID(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			count, err := s.Q.CountWebAuthnCredentials(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			if u.PasswordHash == nil && count <= 1 {
				return nil, apiErr(http.StatusConflict, "last_sign_in_method")
			}
			n, err := s.Q.DeleteWebAuthnCredential(ctx, sqlc.DeleteWebAuthnCredentialParams{ID: in.ID, UserID: p.UserID})
			if err != nil {
				return nil, errInternal()
			}
			if n == 0 {
				return nil, errNotFound()
			}
			if m, _ := s.mfaMethods(ctx, p.UserID); len(m) == 1 && m[0] == loginMethodBackup {
				_ = s.Q.DeleteBackupCodes(ctx, p.UserID)
			}
			s.notify(ctx, p.UserID, "security", "Passkey removed", "If this was not you, change your password now.", "/settings/security")
			_ = s.Audit.Write(ctx, audit.Entry{Action: "user.passkey.delete", TargetType: "passkey", TargetID: in.ID.String()})
			return &emptyOutput{}, nil
		})
}

// storeCredentialUse persists the updated sign counter and backup state.
func (s *Server) storeCredentialUse(ctx context.Context, w *waUser, cred *webauthn.Credential) error {
	for _, r := range w.rows {
		if bytes.Equal(r.CredentialID, cred.ID) {
			blob, err := json.Marshal(cred)
			if err != nil {
				return err
			}
			return s.Q.UpdateWebAuthnCredentialUse(ctx, sqlc.UpdateWebAuthnCredentialUseParams{ID: r.ID, Credential: blob, BackupState: cred.Flags.BackupState})
		}
	}
	return pgx.ErrNoRows
}
