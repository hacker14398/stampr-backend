package razorpay

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/hacker14398/stampr-backend/internal/payment"
)

// Config holds Razorpay credentials and optional HTTP overrides.
type Config struct {
	KeyID         string
	KeySecret     string
	WebhookSecret string
	HTTPClient    *http.Client // optional; defaults to a 10s-timeout client
}

// Gateway is the live Razorpay adapter. Signature verification is fully
// implemented (pure HMAC, verify.go); order creation via the Razorpay SDK is a
// follow-up and currently returns ErrGatewayPermanent (spec §7.2).
type Gateway struct {
	cfg  Config
	http *http.Client
}

var _ payment.Gateway = (*Gateway)(nil)

// New validates config and returns a live Razorpay gateway.
func New(cfg Config) (*Gateway, error) {
	if cfg.KeyID == "" || cfg.KeySecret == "" {
		return nil, fmt.Errorf("razorpay: KeyID and KeySecret are required")
	}
	if cfg.WebhookSecret == "" {
		return nil, fmt.Errorf("razorpay: WebhookSecret is required")
	}
	c := cfg.HTTPClient
	if c == nil {
		c = &http.Client{Timeout: 10 * time.Second}
	}
	return &Gateway{cfg: cfg, http: c}, nil
}

// CreateOrder is not yet wired to the Razorpay SDK. The feature ships fake-first
// (internal/payment/fake); the live SDK client (github.com/razorpay/razorpay-go
// Orders.Create) lands as a follow-up behind this same interface.
func (g *Gateway) CreateOrder(_ context.Context, _ payment.OrderRequest) (payment.OrderResult, error) {
	return payment.OrderResult{}, fmt.Errorf("razorpay: live order creation not configured: %w", payment.ErrGatewayPermanent)
}

// VerifyPaymentSignature checks the Checkout handshake against the API secret.
func (g *Gateway) VerifyPaymentSignature(orderID, paymentID, signature string) bool {
	return VerifyPaymentSignature(orderID, paymentID, signature, g.cfg.KeySecret)
}

// VerifyWebhookSignature checks the webhook HMAC against the webhook secret.
func (g *Gateway) VerifyWebhookSignature(rawBody []byte, signature string) bool {
	return VerifyWebhookSignature(rawBody, signature, g.cfg.WebhookSecret)
}

// KeyID returns the public key id handed to the client to open Checkout.
func (g *Gateway) KeyID() string { return g.cfg.KeyID }
