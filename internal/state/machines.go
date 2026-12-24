package state

import "github.com/hacker14398/stampr-backend/internal/domain"

// s is a shorthand for the string value of a typed status constant.
func s[T ~string](v T) string { return string(v) }

// Booking is the booking state machine (spec §4.3).
var Booking = newMachine("booking", []transitionDef{
	{from: s(domain.BookingStatusDraft), to: s(domain.BookingStatusAwaitingPayment), actors: []Actor{ActorSystem}},
	{from: s(domain.BookingStatusAwaitingPayment), to: s(domain.BookingStatusPaid), actors: []Actor{ActorSystem}},
	{from: s(domain.BookingStatusAwaitingPayment), to: s(domain.BookingStatusDraft), actors: []Actor{ActorSystem}}, // payment failed/abandoned
	{from: s(domain.BookingStatusPaid), to: s(domain.BookingStatusProcessing), actors: []Actor{ActorSystem}},
	{from: s(domain.BookingStatusProcessing), to: s(domain.BookingStatusClosed), actors: []Actor{ActorSystem}},
	{from: s(domain.BookingStatusDraft), to: s(domain.BookingStatusCancelled), actors: []Actor{ActorAccount}},
	{from: s(domain.BookingStatusAwaitingPayment), to: s(domain.BookingStatusCancelled), actors: []Actor{ActorAccount}},
	{from: s(domain.BookingStatusPaid), to: s(domain.BookingStatusCancelled), actors: []Actor{ActorStaff}, requiresReason: true},
	{from: s(domain.BookingStatusProcessing), to: s(domain.BookingStatusCancelled), actors: []Actor{ActorStaff}, requiresReason: true},
})

// Payment is the payment (Razorpay order) state machine (spec §4.4). Every
// payments.status write goes through it. Divergences from spec §4.4 (D14):
//   - created → captured: a capture webhook can arrive without a prior attempt
//     event.
//   - failed → captured: an order we voided (booking cancelled) or expired can
//     still be captured by Razorpay (late authorization, open Checkout). The
//     money is recorded; whether it pays the booking or is flagged for refund
//     is decided by the capture path, not here.
//
// A failed payment attempt does not fail the order: the order moves to
// attempted and stays payable (payment_attempts keeps the per-attempt status).
var Payment = newMachine("payment", []transitionDef{
	{from: s(domain.PaymentStatusCreated), to: s(domain.PaymentStatusAttempted), actors: []Actor{ActorSystem}},
	{from: s(domain.PaymentStatusCreated), to: s(domain.PaymentStatusCaptured), actors: []Actor{ActorSystem}},
	{from: s(domain.PaymentStatusAttempted), to: s(domain.PaymentStatusCaptured), actors: []Actor{ActorSystem}},
	{from: s(domain.PaymentStatusCreated), to: s(domain.PaymentStatusFailed), actors: []Actor{ActorSystem}},   // voided / expired
	{from: s(domain.PaymentStatusAttempted), to: s(domain.PaymentStatusFailed), actors: []Actor{ActorSystem}}, // voided / expired
	{from: s(domain.PaymentStatusFailed), to: s(domain.PaymentStatusCaptured), actors: []Actor{ActorSystem}},  // late capture
	{from: s(domain.PaymentStatusCaptured), to: s(domain.PaymentStatusRefunded), actors: []Actor{ActorSystem}},
	{from: s(domain.PaymentStatusCaptured), to: s(domain.PaymentStatusPartiallyRefunded), actors: []Actor{ActorSystem}},
	{from: s(domain.PaymentStatusPartiallyRefunded), to: s(domain.PaymentStatusRefunded), actors: []Actor{ActorSystem}},
})

// Application is the internal application state machine (spec §4.1). Feature 1
// only exercises the initial state and cancellation, but the full table is the
// source of truth for the payment and admin features that follow.
var Application = newMachine("application", applicationTransitions())

// ActiveStatuses are the post-payment, non-terminal application states. An
// applicant with an application in one of these for a destination + visa type
// cannot be put on a new booking for it (spec 05 POST /bookings 409).
var ActiveStatuses = []domain.ApplicationInternalStatus{
	domain.AppStatusPaymentCompleted, domain.AppStatusInternalReview,
	domain.AppStatusQueryRaisedInternal, domain.AppStatusAdditionalInfoRequested,
	domain.AppStatusReadyForSubmission, domain.AppStatusSubmittedToEmbassy,
	domain.AppStatusEmbassyProcessing, domain.AppStatusDecisionReceived,
	domain.AppStatusApproved, domain.AppStatusOnHold,
}

// CheckoutOrActiveStatuses are ActiveStatuses plus payment_pending: the states
// covered by the uq_one_active_app_per_applicant_destination index (migration
// 000019). An applicant can be on many draft bookings, but only one of them can
// be in checkout or paid at a time.
var CheckoutOrActiveStatuses = append([]domain.ApplicationInternalStatus{domain.AppStatusPaymentPending}, ActiveStatuses...)

func applicationTransitions() []transitionDef {
	staff := []Actor{ActorStaff}
	defs := []transitionDef{
		{from: s(domain.AppStatusDraft), to: s(domain.AppStatusDocumentsPending), actors: []Actor{ActorAccount}},
		// The account withdraws a draft (spec §4.1 `cancelled`: "by user
		// (draft/docs_pending)"); used when a draft booking is cancelled (D13).
		{from: s(domain.AppStatusDraft), to: s(domain.AppStatusCancelled), actors: []Actor{ActorAccount}},
		{from: s(domain.AppStatusDocumentsPending), to: s(domain.AppStatusPaymentPending), actors: []Actor{ActorSystem}},
		{from: s(domain.AppStatusDocumentsPending), to: s(domain.AppStatusCancelled), actors: []Actor{ActorAccount}},
		// Documents (S3/OCR) are deferred, so payment order creation moves an
		// application straight from draft to payment_pending, and a failed/abandoned
		// payment rolls it back (spec §4.1; documents-deferred shortcut).
		{from: s(domain.AppStatusDraft), to: s(domain.AppStatusPaymentPending), actors: []Actor{ActorSystem}},
		{from: s(domain.AppStatusPaymentPending), to: s(domain.AppStatusDraft), actors: []Actor{ActorSystem}},
		{from: s(domain.AppStatusPaymentPending), to: s(domain.AppStatusPaymentCompleted), actors: []Actor{ActorSystem}},
		{from: s(domain.AppStatusPaymentPending), to: s(domain.AppStatusCancelled), actors: []Actor{ActorAccount, ActorStaff}},
		{from: s(domain.AppStatusPaymentCompleted), to: s(domain.AppStatusInternalReview), actors: []Actor{ActorSystem}},
		{from: s(domain.AppStatusInternalReview), to: s(domain.AppStatusQueryRaisedInternal), actors: staff, requiresReason: true},
		{from: s(domain.AppStatusQueryRaisedInternal), to: s(domain.AppStatusInternalReview), actors: staff},
		{from: s(domain.AppStatusInternalReview), to: s(domain.AppStatusAdditionalInfoRequested), actors: staff, requiresReason: true},
		{from: s(domain.AppStatusQueryRaisedInternal), to: s(domain.AppStatusAdditionalInfoRequested), actors: staff, requiresReason: true},
		{from: s(domain.AppStatusAdditionalInfoRequested), to: s(domain.AppStatusInternalReview), actors: []Actor{ActorSystem}},
		{from: s(domain.AppStatusInternalReview), to: s(domain.AppStatusReadyForSubmission), actors: staff},
		{from: s(domain.AppStatusReadyForSubmission), to: s(domain.AppStatusSubmittedToEmbassy), actors: staff},
		{from: s(domain.AppStatusSubmittedToEmbassy), to: s(domain.AppStatusEmbassyProcessing), actors: staff},
		{from: s(domain.AppStatusEmbassyProcessing), to: s(domain.AppStatusDecisionReceived), actors: staff},
		{from: s(domain.AppStatusDecisionReceived), to: s(domain.AppStatusApproved), actors: staff},
		{from: s(domain.AppStatusDecisionReceived), to: s(domain.AppStatusRejected), actors: staff, requiresReason: true},
		{from: s(domain.AppStatusApproved), to: s(domain.AppStatusVisaIssued), actors: staff},
		{from: s(domain.AppStatusVisaIssued), to: s(domain.AppStatusDelivered), actors: []Actor{ActorStaff, ActorSystem}},
		{from: s(domain.AppStatusDelivered), to: s(domain.AppStatusClosed), actors: []Actor{ActorSystem}},
		{from: s(domain.AppStatusRejected), to: s(domain.AppStatusRefundInitiated), actors: staff, requiresReason: true},
		{from: s(domain.AppStatusRefundInitiated), to: s(domain.AppStatusRefundCompleted), actors: []Actor{ActorSystem}},
	}

	// Cross-cutting rules (spec §4.1): any post-payment in-flight state can be
	// put on hold and resumed, or cancelled by staff. Encoded programmatically
	// so the set stays consistent.
	inFlight := []domain.ApplicationInternalStatus{
		domain.AppStatusPaymentCompleted, domain.AppStatusInternalReview,
		domain.AppStatusQueryRaisedInternal, domain.AppStatusAdditionalInfoRequested,
		domain.AppStatusReadyForSubmission, domain.AppStatusSubmittedToEmbassy,
		domain.AppStatusEmbassyProcessing, domain.AppStatusDecisionReceived,
	}
	for _, st := range inFlight {
		defs = append(defs,
			transitionDef{from: s(st), to: s(domain.AppStatusOnHold), actors: staff, requiresReason: true},
			transitionDef{from: s(domain.AppStatusOnHold), to: s(st), actors: staff, requiresReason: true},
			transitionDef{from: s(st), to: s(domain.AppStatusCancelled), actors: staff, requiresReason: true},
		)
	}
	return defs
}

// UserFacing maps an internal application status to the status shown to the
// applicant (spec §4.2). Written alongside internal_status, never computed at
// read time.
func UserFacing(internal domain.ApplicationInternalStatus) domain.ApplicationUserFacingStatus {
	switch internal {
	case domain.AppStatusDraft, domain.AppStatusDocumentsPending, domain.AppStatusPaymentPending:
		return domain.AppUserStatusDraft
	case domain.AppStatusPaymentCompleted:
		return domain.AppUserStatusSubmitted
	case domain.AppStatusInternalReview, domain.AppStatusQueryRaisedInternal,
		domain.AppStatusAdditionalInfoRequested, domain.AppStatusReadyForSubmission,
		domain.AppStatusSubmittedToEmbassy, domain.AppStatusEmbassyProcessing,
		domain.AppStatusDecisionReceived, domain.AppStatusOnHold:
		return domain.AppUserStatusProcessing
	case domain.AppStatusApproved, domain.AppStatusRejected, domain.AppStatusVisaIssued:
		return domain.AppUserStatusDecision
	case domain.AppStatusDelivered, domain.AppStatusClosed, domain.AppStatusCancelled,
		domain.AppStatusRefundInitiated, domain.AppStatusRefundCompleted:
		return domain.AppUserStatusClosed
	default:
		return domain.AppUserStatusProcessing
	}
}
