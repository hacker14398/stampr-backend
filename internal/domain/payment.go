package domain

import (
	"time"

	"github.com/google/uuid"
)

// PaymentStatus is the Razorpay payment lifecycle state (DB enum
// `payment_status`, spec §4.4).
type PaymentStatus string

const (
	PaymentStatusCreated           PaymentStatus = "created"
	PaymentStatusAttempted         PaymentStatus = "attempted"
	PaymentStatusCaptured          PaymentStatus = "captured"
	PaymentStatusFailed            PaymentStatus = "failed"
	PaymentStatusRefunded          PaymentStatus = "refunded"
	PaymentStatusPartiallyRefunded PaymentStatus = "partially_refunded"
)

// Payment is a Razorpay order/payment against a booking (spec §2.12). One
// active payment exists per booking; a failed one may be retried with a fresh
// order and idempotency key.
type Payment struct {
	ID                uuid.UUID
	BookingID         uuid.UUID
	RazorpayOrderID   string
	RazorpayPaymentID *string
	RazorpaySignature *string
	AmountPaise       int64
	Currency          string
	Status            PaymentStatus
	PaymentMethod     *string
	CapturedAt        *time.Time
	FailureReason     *string
	IdempotencyKey    string

	CreatedAt time.Time
	UpdatedAt time.Time
}

// WebhookEvent records a received provider webhook once, keyed by its provider
// event id, so retries are deduped and processing is auditable (spec §7.2).
type WebhookEvent struct {
	ID              uuid.UUID
	Source          string
	ExternalEventID string
	EventType       string
	Payload         []byte
	SignatureValid  bool
	ProcessedAt     *time.Time
	ProcessingError *string
	ReceivedAt      time.Time
}
