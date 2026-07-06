package wiring

import (
	"fmt"
	"log/slog"

	"github.com/itachi47/stampr-backend/internal/config"
	"github.com/itachi47/stampr-backend/internal/payment"
	paymentfake "github.com/itachi47/stampr-backend/internal/payment/fake"
	"github.com/itachi47/stampr-backend/internal/payment/razorpay"
)

// PaymentGateway selects and returns the configured payment adapter.
//
// Switching providers is an env change (PAYMENT_PROVIDER), not a code change:
//   - PAYMENT_PROVIDER=fake     → self-consistent in-memory gateway (default in development)
//   - PAYMENT_PROVIDER=razorpay → live Razorpay adapter (signature verification live;
//     order creation follows once the SDK client lands)
func PaymentGateway(cfg *config.Config, log *slog.Logger) (payment.Gateway, error) {
	switch cfg.PaymentProvider {
	case "", "fake":
		return paymentfake.New(log), nil
	case "razorpay":
		return razorpay.New(razorpay.Config{
			KeyID:         cfg.RazorpayKeyID,
			KeySecret:     cfg.RazorpayKeySecret,
			WebhookSecret: cfg.RazorpayWebhookSecret,
		})
	default:
		return nil, fmt.Errorf("unknown PAYMENT_PROVIDER %q (want fake or razorpay)", cfg.PaymentProvider)
	}
}
