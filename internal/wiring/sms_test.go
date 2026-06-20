package wiring_test

import (
	"log/slog"
	"testing"

	"github.com/itachi47/stampr-backend/internal/config"
	"github.com/itachi47/stampr-backend/internal/sms/fake"
	"github.com/itachi47/stampr-backend/internal/wiring"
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
