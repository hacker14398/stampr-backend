package wiring

import (
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/applicantdoc"
	"github.com/hacker14398/stampr-backend/internal/config"
	"github.com/hacker14398/stampr-backend/internal/document"
	applicantdocshandler "github.com/hacker14398/stampr-backend/internal/http/handlers/applicantdocs"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
)

// ApplicantDocsHandler wires the /me/applicants/{id}/documents routes. It reuses
// the storage + scan seams (and the applicant repo's field cipher) and the same
// bucket/upload config as the application-documents feature.
func ApplicantDocsHandler(cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger) (*applicantdocshandler.Handler, error) {
	store, err := StorageProvider(cfg, log)
	if err != nil {
		return nil, err
	}
	scanner, err := VirusScanner(cfg, log)
	if err != nil {
		return nil, err
	}
	cipher, err := FieldCipher(cfg)
	if err != nil {
		return nil, err
	}
	svc := applicantdoc.NewService(
		postgres.NewApplicantDocRepo(pool),
		postgres.NewApplicantRepo(pool, cipher),
		store,
		scanner,
		document.Buckets{
			Raw:        cfg.StorageRawBucket,
			Clean:      cfg.StorageCleanBucket,
			Quarantine: cfg.StorageQuarantineBucket,
		},
		cfg.MaxUploadBytes,
		cfg.DownloadURLTTL,
	)
	return applicantdocshandler.NewHandler(svc, cfg.MaxUploadBytes), nil
}
