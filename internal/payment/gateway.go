// Package payment defines the payment-gateway contract and the application
// service that drives bookings through the payment lifecycle (ADR-005 / spec
// §7.2).
//
// Callers depend only on Gateway. Concrete vendors (Razorpay, …) live in
// subpackages and are selected at startup in internal/wiring — never imported
// from handlers or domain services. The fake gateway is self-consistent (its
// order IDs and signatures verify against its own methods) so the full
// order → verify → webhook flow is testable without live credentials.
package payment

import (
	"context"
	"errors"
)

// OrderRequest is the input to create a gateway payment order.
type OrderRequest struct {
	AmountPaise int64
	Currency    string
	// Receipt is an internal reference (the booking id) echoed back by the
	// gateway; it is not the idempotency key.
	Receipt string
}

// OrderResult is a created gateway order.
type OrderResult struct {
	OrderID     string
	AmountPaise int64
	Currency    string
}

// Gateway is the payment provider seam. Implementations must honour ctx
// cancellation on network calls. The signature-verification methods are pure
// and side-effect free.
type Gateway interface {
	// CreateOrder registers a payment order with the provider.
	CreateOrder(ctx context.Context, in OrderRequest) (OrderResult, error)
	// VerifyPaymentSignature checks the client-supplied handshake signature
	// (order|payment HMAC) returned by Razorpay Checkout (spec §7.2).
	VerifyPaymentSignature(orderID, paymentID, signature string) bool
	// VerifyWebhookSignature checks the HMAC over the raw webhook body. Must be
	// called on the raw bytes, never re-serialized JSON (spec §7.2).
	VerifyWebhookSignature(rawBody []byte, signature string) bool
	// KeyID is the public key id handed to the client to open Checkout.
	KeyID() string
}

// Sentinel errors callers can branch on. Permanent failures are client-visible
// as dependency_failure; transient failures are retryable.
var (
	ErrGatewayPermanent = errors.New("permanent payment gateway failure")
	ErrGatewayTransient = errors.New("transient payment gateway failure")
)
