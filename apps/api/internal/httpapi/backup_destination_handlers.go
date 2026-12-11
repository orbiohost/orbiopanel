package httpapi

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
)

// Where the server's backups go (PLAN P3-D10, Phase 3 step 4): the local
// backup folder or one S3-compatible bucket, set by an administrator. The
// agent checks the same rules again before it uses them.

var (
	s3EndpointRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?(:[0-9]{1,5})?$`)
	s3BucketRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	s3PrefixRe   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}(/[A-Za-z0-9._-]{1,64}){0,7}$`)
	s3RegionRe   = regexp.MustCompile(`^[a-z0-9-]{0,32}$`)
	s3KeyRe      = regexp.MustCompile(`^[\x21-\x7e]{1,256}$`)
)

type backupDestinationBody struct {
	Kind         string    `json:"kind" enum:"local,s3"`
	Endpoint     string    `json:"endpoint" example:"s3.eu-central-003.backblazeb2.com" doc:"Host name, or host:port; HTTPS"`
	Bucket       string    `json:"bucket"`
	Prefix       string    `json:"prefix" doc:"Folder in the bucket; each account's repository is <prefix>/<account>"`
	Region       string    `json:"region"`
	AccessKeyID  string    `json:"access_key_id"`
	HasSecret    bool      `json:"has_secret" doc:"A secret key is stored (it is never shown)"`
	InsecureHTTP bool      `json:"insecure_http" doc:"Plain HTTP (development servers only)"`
	Key          string    `json:"key" doc:"How snapshots name this destination"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func toBackupDestination(d sqlc.BackupDestination) backupDestinationBody {
	return backupDestinationBody{
		Kind: d.Kind, Endpoint: d.S3Endpoint, Bucket: d.S3Bucket, Prefix: d.S3Prefix, Region: d.S3Region,
		AccessKeyID: d.S3AccessKeyID, HasSecret: d.S3SecretSealed != nil, InsecureHTTP: d.S3InsecureHttp,
		Key: jobs.BackupDestinationKey(d), UpdatedAt: d.UpdatedAt,
	}
}

func validS3Prefix(p string) bool {
	if p == "" {
		return true
	}
	parts := strings.Split(p, "/")
	return s3PrefixRe.MatchString(p) && !slices.Contains(parts, "..") && !slices.Contains(parts, ".")
}

func (s *Server) registerBackupDestination(tags []string) {
	type out struct{ Body backupDestinationBody }
	huma.Register(s.api, op("getBackupDestination", http.MethodGet, "/api/v1/backups/destination", "Where the server's backups go (admins)", tags, false),
		func(ctx context.Context, _ *struct{}) (*out, error) {
			if _, err := s.authorize(ctx, authz.BackupAdmin, authz.Resource{}, "backups", ""); err != nil {
				return nil, err
			}
			d, err := s.Q.GetBackupDestination(ctx)
			if err != nil {
				return nil, errInternal()
			}
			return &out{Body: toBackupDestination(d)}, nil
		})

	type putIn struct {
		Body struct {
			Kind            string `json:"kind" enum:"local,s3"`
			Endpoint        string `json:"endpoint,omitempty" maxLength:"260"`
			Bucket          string `json:"bucket,omitempty" maxLength:"63"`
			Prefix          string `json:"prefix,omitempty" maxLength:"520"`
			Region          string `json:"region,omitempty" maxLength:"32"`
			AccessKeyID     string `json:"access_key_id,omitempty" maxLength:"256"`
			SecretAccessKey string `json:"secret_access_key,omitempty" maxLength:"256" doc:"Empty keeps the stored one"`
			InsecureHTTP    bool   `json:"insecure_http,omitempty"`
		}
	}
	huma.Register(s.api, op("setBackupDestination", http.MethodPut, "/api/v1/backups/destination", "Choose where the server's backups go (admins; needs a recent sign-in)", tags, false),
		func(ctx context.Context, in *putIn) (*out, error) {
			p, err := s.authorize(ctx, authz.BackupAdmin, authz.Resource{}, "backups", "")
			if err != nil {
				return nil, err
			}
			if err := s.requireReauth(p); err != nil {
				return nil, err
			}
			if s.Keys == nil {
				return nil, apiErr(http.StatusServiceUnavailable, "backups_unavailable")
			}
			b := in.Body
			old, err := s.Q.GetBackupDestination(ctx)
			if err != nil {
				return nil, errInternal()
			}
			params := sqlc.UpdateBackupDestinationParams{Kind: "local"}
			if b.Kind == "s3" {
				b.Endpoint, b.Bucket, b.Region = strings.ToLower(strings.TrimSpace(b.Endpoint)), strings.TrimSpace(b.Bucket), strings.TrimSpace(b.Region)
				b.Prefix = strings.Trim(strings.TrimSpace(b.Prefix), "/")
				sealed := old.S3SecretSealed
				if b.SecretAccessKey != "" {
					if !s3KeyRe.MatchString(b.SecretAccessKey) {
						return nil, apiErr(http.StatusUnprocessableEntity, "invalid_backup_destination")
					}
					if sealed, err = s.Keys.Seal([]byte(b.SecretAccessKey), jobs.BackupDestinationAAD); err != nil {
						return nil, errInternal()
					}
				}
				if !s3EndpointRe.MatchString(b.Endpoint) || !s3BucketRe.MatchString(b.Bucket) || !validS3Prefix(b.Prefix) ||
					!s3RegionRe.MatchString(b.Region) || !s3KeyRe.MatchString(b.AccessKeyID) || sealed == nil {
					return nil, apiErr(http.StatusUnprocessableEntity, "invalid_backup_destination")
				}
				if b.InsecureHTTP && (s.Cfg == nil || !s.Cfg.DevMode) {
					return nil, apiErr(http.StatusUnprocessableEntity, "invalid_backup_destination")
				}
				params = sqlc.UpdateBackupDestinationParams{
					Kind: "s3", S3Endpoint: b.Endpoint, S3Bucket: b.Bucket, S3Prefix: b.Prefix, S3Region: b.Region,
					S3AccessKeyID: b.AccessKeyID, S3SecretSealed: sealed, S3InsecureHttp: b.InsecureHTTP,
				}
			}
			d, err := s.Q.UpdateBackupDestination(ctx, params)
			if err != nil {
				return nil, errInternal()
			}
			_ = s.Audit.Write(ctx, audit.Entry{Action: "backup.destination", TargetType: "system", TargetID: "backups", Result: audit.Success, Metadata: map[string]any{
				"from": jobs.BackupDestinationKey(old), "to": jobs.BackupDestinationKey(d), "secret_changed": b.Kind == "s3" && b.SecretAccessKey != "",
			}})
			return &out{Body: toBackupDestination(d)}, nil
		})
}
