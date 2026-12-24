package wiring

import (
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/config"
	paymentshandler "github.com/hacker14398/stampr-backend/internal/http/handlers/payments"
	"github.com/hacker14398/stampr-backend/internal/payment"
	paymentfake "github.com/hacker14398/stampr-backend/internal/payment/fake"
	"github.com/hacker14398/stampr-backend/internal/payment/razorpay"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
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

// PaymentsHandler wires the /api/v1/payments and /api/v1/webhooks/razorpay
// routes: the selected gateway plus the payment and booking repos.
func PaymentsHandler(cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger) (*paymentshandler.Handler, error) {
	gateway, err := PaymentGateway(cfg, log)
	if err != nil {
		return nil, err
	}
	svc := payment.NewService(
		postgres.NewPaymentRepo(pool),
		postgres.NewBookingRepo(pool),
		gateway,
		log,
	)
	return paymentshandler.NewHandler(svc), nil
}
