package wiring_test

import (
	"log/slog"
	"testing"

	"github.com/hacker14398/stampr-backend/internal/config"
	emailfake "github.com/hacker14398/stampr-backend/internal/email/fake"
	"github.com/hacker14398/stampr-backend/internal/email/smtp"
	"github.com/hacker14398/stampr-backend/internal/sms/fake"
	"github.com/hacker14398/stampr-backend/internal/wiring"
)

func TestSMSProviderFake(t *testing.T) {
	cfg := &config.Config{SMSProvider: "fake"}
	p, err := wiring.SMSProvider(cfg, slog.Default())
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	if _, ok := p.(*fake.Provider); !ok {
		t.Fatalf("expected fake provider, got %T", p)
	}
}

func TestSMSProviderUnknown(t *testing.T) {
	cfg := &config.Config{SMSProvider: "twilio"}
	if _, err := wiring.SMSProvider(cfg, slog.Default()); err == nil {
		t.Fatal("expected error for unknown provider")
	}
}

func TestSMSProviderMSG91RequiresKey(t *testing.T) {
	cfg := &config.Config{SMSProvider: "msg91"}
	if _, err := wiring.SMSProvider(cfg, slog.Default()); err == nil {
		t.Fatal("expected error without auth key")
	}
}

func TestEmailProviderSelection(t *testing.T) {
	p, err := wiring.EmailProvider(&config.Config{EmailProvider: "fake"}, slog.Default())
	if _, ok := p.(*emailfake.Provider); err != nil || !ok {
		t.Fatalf("fake: %T %v", p, err)
	}
	p, err = wiring.EmailProvider(&config.Config{EmailProvider: "smtp", SMTPHost: "localhost", SMTPPort: 1025, SMTPTLS: "none"}, slog.Default())
	if _, ok := p.(*smtp.Sender); err != nil || !ok {
		t.Fatalf("smtp: %T %v", p, err)
	}
	if _, err := wiring.EmailProvider(&config.Config{EmailProvider: "smtp"}, slog.Default()); err == nil {
		t.Fatal("smtp without host accepted")
	}
	if _, err := wiring.EmailProvider(&config.Config{EmailProvider: "ses"}, slog.Default()); err == nil {
		t.Fatal("unknown provider accepted")
	}
}

func TestWebLinksUseWebBaseURL(t *testing.T) {
	links := wiring.WebLinks(&config.Config{WebBaseURL: "https://stampr.in"})
	if got := links.PasswordReset("t"); got != "https://stampr.in/reset/confirm?token=t" {
		t.Fatalf("reset link %q", got)
	}
}
