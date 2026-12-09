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
)

type backupCodesOut struct {
	Body struct {
		Codes []string `json:"codes" doc:"Shown once. Each code works one time."`
	}
}

// replaceBackupCodes atomically swaps a user's backup codes for fresh ones.
func (s *Server) replaceBackupCodes(ctx context.Context, userID uuid.UUID) ([]string, error) {
	codes := auth.GenerateBackupCodes(auth.BackupCodeCount)
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := s.Q.WithTx(tx)
		if err := q.DeleteBackupCodes(ctx, userID); err != nil {
			return err
		}
		for _, c := range codes {
			norm, _ := auth.NormalizeBackupCode(c)
			if err := q.InsertBackupCode(ctx, sqlc.InsertBackupCodeParams{UserID: userID, CodeHash: auth.HashBackupCode(s.backupKey, norm)}); err != nil {
				return err
			}
		}
		return nil
	})
	return codes, err
}

func (s *Server) registerMFA() {
	tags := []string{"security"}

	type setupOut struct {
		Body struct {
			Secret     string `json:"secret" doc:"Base32 secret for manual entry."`
			OtpauthURI string `json:"otpauth_uri" doc:"Render as a QR code in the browser."`
		}
	}
	huma.Register(s.api, op("startTotpSetup", http.MethodPost, "/api/v1/me/totp/setup", "Start authenticator-app setup", tags, false),
		func(ctx context.Context, _ *struct{}) (*setupOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.requireReauth(p); err != nil {
				return nil, err
			}
			existing, err := s.Q.GetTOTP(ctx, p.UserID)
			if err == nil && existing.ConfirmedAt != nil {
				return nil, apiErr(http.StatusConflict, "totp_already_enabled")
			} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, errInternal()
			}
			key, err := auth.GenerateTOTP("Orbiopanel", p.Email)
			if err != nil {
				return nil, errInternal()
			}
			sealed, err := s.Keys.Seal([]byte(key.Secret), totpAAD(p.UserID))
			if err != nil {
				return nil, errInternal()
			}
			if err := s.Q.UpsertPendingTOTP(ctx, sqlc.UpsertPendingTOTPParams{UserID: p.UserID, SecretEnc: sealed}); err != nil {
				return nil, errInternal()
			}
			o := &setupOut{}
			o.Body.Secret, o.Body.OtpauthURI = key.Secret, key.URL
			return o, nil
		})

	huma.Register(s.api, op("confirmTotpSetup", http.MethodPost, "/api/v1/me/totp/confirm", "Confirm authenticator-app setup with a code", tags, false),
		func(ctx context.Context, in *codeInput) (*backupCodesOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.requireReauth(p); err != nil {
				return nil, err
			}
			row, err := s.Q.GetTOTP(ctx, p.UserID)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, apiErr(http.StatusConflict, "totp_setup_not_started")
			} else if err != nil {
				return nil, errInternal()
			}
			if row.ConfirmedAt != nil {
				return nil, apiErr(http.StatusConflict, "totp_already_enabled")
			}
			secret, err := s.Keys.Open(row.SecretEnc, totpAAD(p.UserID))
			if err != nil {
				return nil, errInternal()
			}
			step, err := auth.MatchTOTP(string(secret), in.Body.Code, s.now())
			if err != nil {
				return nil, apiErr(http.StatusUnprocessableEntity, "invalid_code")
			}
			n, err := s.Q.ConfirmTOTP(ctx, sqlc.ConfirmTOTPParams{UserID: p.UserID, LastUsedStep: &step})
			if err != nil || n != 1 {
				return nil, errInternal()
			}
			codes, err := s.replaceBackupCodes(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			s.notify(ctx, p.UserID, "security", "Authenticator app enabled", "Two-factor authentication is now on.", "/settings/security")
			_ = s.Audit.Write(ctx, audit.Entry{Action: "user.totp.enable", TargetType: "user", TargetID: p.UserID.String()})
			o := &backupCodesOut{}
			o.Body.Codes = codes
			return o, nil
		})

	huma.Register(s.api, op("disableTotp", http.MethodDelete, "/api/v1/me/totp", "Turn off the authenticator app", tags, false),
		func(ctx context.Context, _ *struct{}) (*emptyOutput, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.requireReauth(p); err != nil {
				return nil, err
			}
			if err := s.Q.DeleteTOTP(ctx, p.UserID); err != nil {
				return nil, errInternal()
			}
			if n, _ := s.Q.CountWebAuthnCredentials(ctx, p.UserID); n == 0 {
				_ = s.Q.DeleteBackupCodes(ctx, p.UserID) // no second factor left to back up
			}
			s.notify(ctx, p.UserID, "security", "Authenticator app removed", "If this was not you, change your password now.", "/settings/security")
			_ = s.Audit.Write(ctx, audit.Entry{Action: "user.totp.disable", TargetType: "user", TargetID: p.UserID.String()})
			return &emptyOutput{}, nil
		})

	huma.Register(s.api, op("regenerateBackupCodes", http.MethodPost, "/api/v1/me/backup-codes", "Replace all backup codes", tags, false),
		func(ctx context.Context, _ *struct{}) (*backupCodesOut, error) {
			p, err := s.active(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.requireReauth(p); err != nil {
				return nil, err
			}
			methods, err := s.mfaMethods(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			if len(methods) == 0 {
				return nil, apiErr(http.StatusConflict, "mfa_not_enabled")
			}
			codes, err := s.replaceBackupCodes(ctx, p.UserID)
			if err != nil {
				return nil, errInternal()
			}
			_ = s.Audit.Write(ctx, audit.Entry{Action: "user.backup_codes.regenerate", TargetType: "user", TargetID: p.UserID.String()})
			o := &backupCodesOut{}
			o.Body.Codes = codes
			return o, nil
		})
}
