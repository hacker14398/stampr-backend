// Package wiring constructs runtime dependencies (adapters, etc.) from config.
// This is the only place that imports concrete provider packages (ADR-005).
package wiring

import (
	"fmt"
	"log/slog"

	"github.com/hacker14398/stampr-backend/internal/config"
	"github.com/hacker14398/stampr-backend/internal/notify/template"
	"github.com/hacker14398/stampr-backend/internal/sms"
	"github.com/hacker14398/stampr-backend/internal/sms/fake"
	"github.com/hacker14398/stampr-backend/internal/sms/msg91"
)

// TemplateRegistry builds the centralized message template registry from config.
func TemplateRegistry(cfg *config.Config) *template.Registry {
	return template.NewRegistry(cfg.MSG91FlowOverrides)
}

// SMSProvider selects and returns the configured SMS adapter.
//
// Switching providers is an env change (SMS_PROVIDER), not a code change:
//   - SMS_PROVIDER=fake   → logs rendered templates locally (default in development)
//   - SMS_PROVIDER=msg91  → MSG91 v5 flow API (requires MSG91_AUTH_KEY + MSG91_FLOW_*)
func SMSProvider(cfg *config.Config, log *slog.Logger) (sms.Provider, error) {
	reg := TemplateRegistry(cfg)
	switch cfg.SMSProvider {
	case "", "fake":
		return fake.New(log, reg), nil
	case "msg91":
		return msg91.New(msg91.Config{
			AuthKey:  cfg.MSG91AuthKey,
			SenderID: cfg.MSG91SenderID,
			Registry: reg,
		})
	default:
		return nil, fmt.Errorf("unknown SMS_PROVIDER %q (want fake or msg91)", cfg.SMSProvider)
	}
}
