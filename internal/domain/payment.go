package domain

import (
	"time"

	"github.com/google/uuid"
)

// PaymentStatus is the Razorpay order lifecycle state (DB enum
// `payment_status`, spec §4.4). A payments row is one Razorpay order; the
// individual payment attempts on it live in payment_attempts.
type PaymentStatus string

const (
	PaymentStatusCreated           PaymentStatus = "created"
	PaymentStatusAttempted         PaymentStatus = "attempted"
	PaymentStatusCaptured          PaymentStatus = "captured"
	PaymentStatusFailed            PaymentStatus = "failed"
	PaymentStatusRefunded          PaymentStatus = "refunded"
	PaymentStatusPartiallyRefunded PaymentStatus = "partially_refunded"
)

// IsOpen reports whether an order in this status can still be paid.
func (s PaymentStatus) IsOpen() bool {
	return s == PaymentStatusCreated || s == PaymentStatusAttempted
}

// Payment is a Razorpay order against a booking (spec §2.12). At most one open
// (created/attempted) payment exists per booking. AccountID is denormalized
// from the booking so idempotency keys can be scoped per account.
type Payment struct {
	ID                uuid.UUID
	AccountID         uuid.UUID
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

// PaymentAttemptStatus is the outcome of one Razorpay payment id on an order
// (DB enum `payment_attempt_status`).
type PaymentAttemptStatus string

const (
	PaymentAttemptFailed   PaymentAttemptStatus = "failed"
	PaymentAttemptCaptured PaymentAttemptStatus = "captured"
)

// PaymentAttemptFlag marks a captured attempt that needs staff action (DB enum
// `payment_attempt_flag`).
type PaymentAttemptFlag string

const (
	// PaymentFlagRefundRequired: money was captured but could not be applied to
	// the booking (cancelled, already paid, or re-priced since the order).
	PaymentFlagRefundRequired PaymentAttemptFlag = "refund_required"
	// PaymentFlagAmountMismatch: the captured amount or currency differs from
	// the order; the booking is not marked paid.
	PaymentFlagAmountMismatch PaymentAttemptFlag = "amount_mismatch"
)

// GatewayPayment is a payment entity as reported by a provider webhook.
type GatewayPayment struct {
	OrderID          string
	PaymentID        string
	AmountPaise      int64
	Currency         string
	Method           string
	ErrorCode        string
	ErrorDescription string
}

// CaptureOutcome is what recording a captured payment did.
type CaptureOutcome string

const (
	// CaptureApplied: the booking moved to paid and its applications to
	// payment_completed.
	CaptureApplied CaptureOutcome = "applied"
	// CaptureDuplicate: this payment id was already recorded as captured.
	CaptureDuplicate CaptureOutcome = "duplicate"
	// CaptureRefundRequired: recorded and flagged; the booking was not payable.
	CaptureRefundRequired CaptureOutcome = "refund_required"
	// CaptureAmountMismatch: recorded and flagged; amount/currency differ from
	// the order, so the booking was not marked paid.
	CaptureAmountMismatch CaptureOutcome = "amount_mismatch"
)

// CaptureResult reports the outcome of recording a capture, with the facts
// needed to log it.
type CaptureResult struct {
	Outcome       CaptureOutcome
	PaymentID     uuid.UUID
	BookingID     uuid.UUID
	BookingStatus BookingStatus // booking status after the change
	OrderAmount   int64
	OrderCurrency string
	Reason        string // why a capture was flagged; empty when applied
}

// FailureOutcome is what recording a failed payment attempt did.
type FailureOutcome string

const (
	// FailureRecorded: a new failed attempt was recorded; the order stays open.
	FailureRecorded FailureOutcome = "recorded"
	// FailureDuplicate: this payment id was already recorded as failed.
	FailureDuplicate FailureOutcome = "duplicate"
	// FailureIgnoredCaptured: this payment id is already captured; a captured
	// attempt is never overwritten by a later failure.
	FailureIgnoredCaptured FailureOutcome = "ignored_captured"
)

// WebhookEvent records a received provider webhook once, keyed by its provider
// event id, so retries are deduped and processing is auditable (spec §7.2).
// ProcessedAt is set only when processing succeeded; a failed run leaves it
// nil and records ProcessingError, so a redelivery is processed again.
type WebhookEvent struct {
	ID                 uuid.UUID
	Source             string
	ExternalEventID    string
	EventType          string
	Payload            []byte
	SignatureValid     bool
	ProcessedAt        *time.Time
	ProcessingError    *string
	ProcessingAttempts int
	LastAttemptedAt    *time.Time
	ReceivedAt         time.Time
}
