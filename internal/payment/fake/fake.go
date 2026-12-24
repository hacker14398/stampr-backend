// Package fake implements payment.Gateway for local development and tests.
//
// It never contacts Razorpay: CreateOrder mints a deterministic order id, and
// signatures are HMACs under a fixed fake secret, so the full
// order → verify → webhook flow verifies end to end. Tests forge acceptable
// signatures via SignPayment / SignWebhook.
package fake

import (
	"context"
	"log/slog"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/payment"
	"github.com/hacker14398/stampr-backend/internal/payment/razorpay"
)

// fakeSecret signs fake orders and webhooks. Deterministic so tests can forge a
// valid signature the same way the gateway verifies it. Never used in prod.
const fakeSecret = "fake-razorpay-secret" // #nosec G101 -- deterministic fake secret, never used in production

// fakeKeyID is the public key id returned to clients in dev.
const fakeKeyID = "rzp_test_fake"

// Gateway is a self-consistent in-memory payment gateway. Safe for dev/tests;
// never use in production.
type Gateway struct {
	log  *slog.Logger
	mu   sync.Mutex
	last payment.OrderResult
}

var _ payment.Gateway = (*Gateway)(nil)

// New returns a fake payment gateway.
func New(log *slog.Logger) *Gateway {
	if log == nil {
		log = slog.Default()
	}
	return &Gateway{log: log}
}

// CreateOrder mints a deterministic order id from the receipt (booking id).
func (g *Gateway) CreateOrder(ctx context.Context, in payment.OrderRequest) (payment.OrderResult, error) {
	if err := ctx.Err(); err != nil {
		return payment.OrderResult{}, err
	}
	res := payment.OrderResult{
		// Unique per call like Razorpay, so a retry after a failed payment
		// gets a new order instead of colliding on razorpay_order_id.
		OrderID:     "order_fake_" + strings.ReplaceAll(uuid.NewString(), "-", ""),
		AmountPaise: in.AmountPaise,
		Currency:    in.Currency,
	}
	g.mu.Lock()
	g.last = res
	g.mu.Unlock()
	g.log.DebugContext(ctx, "fake payment: order created",
		slog.String("order_id", res.OrderID),
		slog.Int64("amount_paise", res.AmountPaise),
	)
	return res, nil
}

// VerifyPaymentSignature validates a signature produced by SignPayment.
func (g *Gateway) VerifyPaymentSignature(orderID, paymentID, signature string) bool {
	return razorpay.VerifyPaymentSignature(orderID, paymentID, signature, fakeSecret)
}

// VerifyWebhookSignature validates a signature produced by SignWebhook.
func (g *Gateway) VerifyWebhookSignature(rawBody []byte, signature string) bool {
	return razorpay.VerifyWebhookSignature(rawBody, signature, fakeSecret)
}

// KeyID returns the fake public key id.
func (g *Gateway) KeyID() string { return fakeKeyID }

// LastOrder returns the most recently created order (test helper).
func (g *Gateway) LastOrder() (payment.OrderResult, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.last, g.last.OrderID != ""
}

// SignPayment forges a Checkout-handshake signature the fake gateway accepts
// (test/dev helper).
func SignPayment(orderID, paymentID string) string {
	return razorpay.Sign(orderID+"|"+paymentID, fakeSecret)
}

// SignWebhook forges a webhook signature the fake gateway accepts (test/dev
// helper).
func SignWebhook(rawBody []byte) string {
	return razorpay.Sign(string(rawBody), fakeSecret)
}
