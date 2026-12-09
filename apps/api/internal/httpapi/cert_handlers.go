package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/certs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/dnscheck"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
)

// registerCertificates adds the HTTPS certificate endpoints. Each change
// runs through the account's apply job, which rewrites the edge config.
func (s *Server) registerCertificates(accepted func(id, method, path, summary string) huma.Operation) {
	type domainIDIn struct {
		ID uuid.UUID `path:"id"`
	}

	huma.Register(s.api, accepted("requestCertificate", http.MethodPost, "/api/v1/domains/{id}/certificate",
		"Request (or retry) an automatic HTTPS certificate; checks DNS first"),
		func(ctx context.Context, in *domainIDIn) (*siteChange, error) {
			d, site, a, err := s.loadDomainFor(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if err := requireNotDeleting(site); err != nil {
				return nil, err
			}
			if err := s.limit(ctx, ratelimit.CertPerAccount, a.ID.String()); err != nil {
				return nil, err
			}
			// Only ask the CA once the name points here, so failed
			// validations do not use up the server's rate limits.
			_, res, err := s.checkDNS(ctx, d)
			if err != nil {
				return nil, err
			}
			if res.Status != dnscheck.OK && res.Status != dnscheck.Unconfigured {
				return nil, apiErr(http.StatusConflict, "dns_not_ready")
			}
			return s.changeSites(ctx, a, "certificate.request", map[string]any{"name": d.Name}, func(q *sqlc.Queries) (sqlc.Site, error) {
				if _, err := q.RequestACMECertificate(ctx, d.ID); err != nil {
					return site, err
				}
				return site, q.MarkSiteProvisioning(ctx, site.ID)
			})
		})

	type uploadIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Certificate string `json:"certificate" minLength:"1" maxLength:"32768" doc:"PEM certificate chain, the domain's certificate first"`
			PrivateKey  string `json:"private_key" minLength:"1" maxLength:"16384" doc:"PEM private key of the certificate (RSA 2048+, ECDSA P-256/P-384 or Ed25519)"`
		}
	}
	huma.Register(s.api, accepted("uploadCertificate", http.MethodPut, "/api/v1/domains/{id}/certificate",
		"Use your own HTTPS certificate for a domain"),
		func(ctx context.Context, in *uploadIn) (*siteChange, error) {
			d, site, a, err := s.loadDomainFor(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if err := requireNotDeleting(site); err != nil {
				return nil, err
			}
			if err := s.limit(ctx, ratelimit.CertPerAccount, a.ID.String()); err != nil {
				return nil, err
			}
			up, err := certs.ParseUpload(d.Name, in.Body.Certificate, in.Body.PrivateKey, s.now())
			if err != nil {
				code := certs.ErrInvalid.Error()
				for _, e := range []error{certs.ErrKeyMismatch, certs.ErrWrongDomain, certs.ErrExpired, certs.ErrWeakKey} {
					if errors.Is(err, e) {
						code = e.Error()
					}
				}
				return nil, apiErr(http.StatusUnprocessableEntity, code)
			}
			sealed, err := s.Keys.Seal([]byte(up.KeyPEM), certs.KeyAAD(d.ID.String()))
			if err != nil {
				return nil, errInternal()
			}
			nb, na, issuer := up.NotBefore, up.NotAfter, up.Issuer
			meta := map[string]any{"name": d.Name, "issuer": issuer, "not_after": na}
			return s.changeSites(ctx, a, "certificate.upload", meta, func(q *sqlc.Queries) (sqlc.Site, error) {
				if _, err := q.UploadCertificate(ctx, sqlc.UploadCertificateParams{
					DomainID: d.ID, Status: certs.StatusFor(nb, na, s.now()), NotBefore: &nb, NotAfter: &na,
					Issuer: &issuer, CertPem: &up.CertPEM, KeyEnc: sealed,
				}); err != nil {
					return site, err
				}
				return site, q.MarkSiteProvisioning(ctx, site.ID)
			})
		})

	huma.Register(s.api, accepted("deleteCertificate", http.MethodDelete, "/api/v1/domains/{id}/certificate",
		"Stop using an uploaded certificate (an automatic one is requested if DNS points here)"),
		func(ctx context.Context, in *domainIDIn) (*siteChange, error) {
			d, site, a, err := s.loadDomainFor(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if err := requireNotDeleting(site); err != nil {
				return nil, err
			}
			c, err := s.Q.GetCertificate(ctx, d.ID)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, errNotFound()
			} else if err != nil {
				return nil, errInternal()
			}
			if c.Source != certs.SourceUploaded {
				return nil, apiErr(http.StatusConflict, "certificate_not_uploaded")
			}
			return s.changeSites(ctx, a, "certificate.remove", map[string]any{"name": d.Name}, func(q *sqlc.Queries) (sqlc.Site, error) {
				if err := q.DeleteCertificate(ctx, d.ID); err != nil {
					return site, err
				}
				return site, q.MarkSiteProvisioning(ctx, site.ID)
			})
		})
}
