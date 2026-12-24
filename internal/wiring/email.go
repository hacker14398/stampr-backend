package wiring

import (
	"fmt"
	"log/slog"

	"github.com/hacker14398/stampr-backend/internal/config"
	"github.com/hacker14398/stampr-backend/internal/email"
	"github.com/hacker14398/stampr-backend/internal/email/fake"
	"github.com/hacker14398/stampr-backend/internal/email/smtp"
	"github.com/hacker14398/stampr-backend/internal/weblink"
)

// EmailProvider selects and returns the configured email adapter.
//
// Switching providers is an env change (EMAIL_PROVIDER), not a code change:
//   - EMAIL_PROVIDER=fake → logs rendered messages locally (default in development)
//   - EMAIL_PROVIDER=smtp → any SMTP relay (SES SMTP endpoint, Mailpit locally);
//     SMTP_HOST, SMTP_PORT, SMTP_TLS, SMTP_USERNAME/SMTP_PASSWORD, SMTP_TIMEOUT
func EmailProvider(cfg *config.Config, log *slog.Logger) (email.Provider, error) {
	switch cfg.EmailProvider {
	case "", "fake":
		return fake.New(log), nil
	case "smtp":
		return smtp.New(smtp.Config{
			Host:     cfg.SMTPHost,
			Port:     cfg.SMTPPort,
			Username: cfg.SMTPUsername,
			Password: cfg.SMTPPassword,
			TLS:      cfg.SMTPTLS,
			Timeout:  cfg.SMTPTimeout,
		})
	default:
		return nil, fmt.Errorf("unknown EMAIL_PROVIDER %q (want fake or smtp)", cfg.EmailProvider)
	}
}

// WebLinks builds the web-app links that go into emails (WEB_BASE_URL).
func WebLinks(cfg *config.Config) weblink.Builder {
	return weblink.New(cfg.WebBaseURL)
}
