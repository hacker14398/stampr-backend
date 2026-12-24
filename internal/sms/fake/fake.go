// Package fake implements sms.Provider for local development and tests.
package fake

import (
	"context"
	"log/slog"
	"sync"

	"github.com/hacker14398/stampr-backend/internal/notify/template"
	"github.com/hacker14398/stampr-backend/internal/sms"
)

// Provider logs SMS instead of sending. Safe for dev; never use in production.
type Provider struct {
	log      *slog.Logger
	registry *template.Registry
	mu       sync.Mutex
	last     map[string]string // phone -> last OTP (for tests)
}

// New returns a fake SMS provider.
func New(log *slog.Logger, registry *template.Registry) *Provider {
	if log == nil {
		log = slog.Default()
	}
	if registry == nil {
		registry = template.NewRegistry(nil)
	}
	return &Provider{log: log, registry: registry, last: make(map[string]string)}
}

// LastOTP returns the most recent OTP sent to phone (test helper).
func (p *Provider) LastOTP(phone sms.E164Phone) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	code, ok := p.last[string(phone)]
	return code, ok
}

func (p *Provider) SendOTP(ctx context.Context, phone sms.E164Phone, code string, key template.Key) (sms.MessageID, error) {
	return p.send(ctx, phone, key, map[string]string{"otp": code}, code)
}

func (p *Provider) SendTransactional(ctx context.Context, phone sms.E164Phone, key template.Key, vars map[string]string) (sms.MessageID, error) {
	return p.send(ctx, phone, key, vars, "")
}

func (p *Provider) send(ctx context.Context, phone sms.E164Phone, key template.Key, vars map[string]string, otp string) (sms.MessageID, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if phone == "" {
		return "", sms.ErrInvalidPhone
	}
	if otp != "" {
		p.mu.Lock()
		p.last[string(phone)] = otp
		p.mu.Unlock()
	}

	preview, err := p.registry.Preview(key, vars)
	if err != nil {
		return "", err
	}

	p.log.DebugContext(ctx, "fake sms: message sent",
		slog.String("phone", string(phone)),
		slog.String("template", string(key)),
		slog.String("body", preview),
	)
	return sms.MessageID("fake-" + string(key)), nil
}
