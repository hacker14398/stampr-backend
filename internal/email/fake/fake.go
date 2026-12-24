// Package fake implements email.Provider for local development and tests.
package fake

import (
	"context"
	"log/slog"
	"sync"

	"github.com/hacker14398/stampr-backend/internal/email"
)

// Provider logs email instead of sending. Safe for dev; never use in production.
type Provider struct {
	log  *slog.Logger
	mu   sync.Mutex
	last map[string]email.Message // recipient -> last message (for tests)
}

// New returns a fake email provider.
func New(log *slog.Logger) *Provider {
	if log == nil {
		log = slog.Default()
	}
	return &Provider{log: log, last: make(map[string]email.Message)}
}

// LastMessage returns the most recent message sent to addr (test helper).
func (p *Provider) LastMessage(addr email.Address) (email.Message, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	m, ok := p.last[string(addr)]
	return m, ok
}

func (p *Provider) Send(ctx context.Context, from, to email.Address, msg email.Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if to == "" {
		return email.ErrInvalidAddress
	}

	p.mu.Lock()
	p.last[string(to)] = msg
	p.mu.Unlock()

	p.log.DebugContext(ctx, "fake email: message sent",
		slog.String("from", string(from)),
		slog.String("to", string(to)),
		slog.String("subject", msg.Subject),
		slog.String("body", msg.Text),
	)
	return nil
}
