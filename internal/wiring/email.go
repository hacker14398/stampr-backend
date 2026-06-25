package wiring

import (
	"fmt"
	"log/slog"

	"github.com/itachi47/stampr-backend/internal/config"
	"github.com/itachi47/stampr-backend/internal/email"
	"github.com/itachi47/stampr-backend/internal/email/fake"
)

// EmailProvider selects and returns the configured email adapter.
//
// Switching providers is an env change (EMAIL_PROVIDER), not a code change:
//   - EMAIL_PROVIDER=fake → logs rendered messages locally (default in development)
//
// Real providers (e.g. SES) are added here as they land.
func EmailProvider(cfg *config.Config, log *slog.Logger) (email.Provider, error) {
	switch cfg.EmailProvider {
	case "", "fake":
		return fake.New(log), nil
	default:
		return nil, fmt.Errorf("unknown EMAIL_PROVIDER %q (want fake)", cfg.EmailProvider)
	}
}
