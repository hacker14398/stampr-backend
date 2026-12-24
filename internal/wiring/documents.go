package wiring

import (
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/config"
	"github.com/hacker14398/stampr-backend/internal/document"
	documentshandler "github.com/hacker14398/stampr-backend/internal/http/handlers/documents"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
	"github.com/hacker14398/stampr-backend/internal/scan"
	scanfake "github.com/hacker14398/stampr-backend/internal/scan/fake"
	"github.com/hacker14398/stampr-backend/internal/storage"
	storagefake "github.com/hacker14398/stampr-backend/internal/storage/fake"
)

// StorageProvider selects the configured object-storage backend.
//
// Switching backends is an env change (STORAGE_PROVIDER), not a code change:
//   - STORAGE_PROVIDER=fake → in-memory store (default in development)
//   - STORAGE_PROVIDER=s3   → AWS S3 (adapter added once it lands)
func StorageProvider(cfg *config.Config, _ *slog.Logger) (storage.Provider, error) {
	switch cfg.StorageProvider {
	case "", "fake":
		return storagefake.New(), nil
	case "s3":
		return nil, fmt.Errorf("STORAGE_PROVIDER=s3 not implemented yet (use fake)")
	default:
		return nil, fmt.Errorf("unknown STORAGE_PROVIDER %q (want fake or s3)", cfg.StorageProvider)
	}
}

// VirusScanner selects the configured antivirus engine.
//
//   - SCAN_PROVIDER=fake   → EICAR-token detector (default in development)
//   - SCAN_PROVIDER=clamav → ClamAV (adapter added once it lands)
func VirusScanner(cfg *config.Config, _ *slog.Logger) (scan.Scanner, error) {
	switch cfg.ScanProvider {
	case "", "fake":
		return scanfake.New(), nil
	case "clamav":
		return nil, fmt.Errorf("SCAN_PROVIDER=clamav not implemented yet (use fake)")
	default:
		return nil, fmt.Errorf("unknown SCAN_PROVIDER %q (want fake or clamav)", cfg.ScanProvider)
	}
}

// DocumentsHandler wires the application-document routes: storage + scan seams,
// the document + booking repos, and the service.
func DocumentsHandler(cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger) (*documentshandler.Handler, error) {
	store, err := StorageProvider(cfg, log)
	if err != nil {
		return nil, err
	}
	scanner, err := VirusScanner(cfg, log)
	if err != nil {
		return nil, err
	}
	svc := document.NewService(
		postgres.NewDocumentRepo(pool),
		postgres.NewBookingRepo(pool),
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
	return documentshandler.NewHandler(svc, cfg.MaxUploadBytes), nil
}
