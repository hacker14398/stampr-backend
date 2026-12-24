package state_test

import (
	"errors"
	"testing"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/state"
)

func TestBookingTransitions(t *testing.T) {
	d := string(domain.BookingStatusDraft)
	cancelled := string(domain.BookingStatusCancelled)
	awaiting := string(domain.BookingStatusAwaitingPayment)
	paid := string(domain.BookingStatusPaid)

	// Account may cancel a draft.
	if err := state.Booking.Can(d, cancelled, state.ActorAccount, ""); err != nil {
		t.Fatalf("draft->cancelled by account: %v", err)
	}
	// System, not the account, initiates payment.
	if err := state.Booking.Can(d, awaiting, state.ActorSystem, ""); err != nil {
		t.Fatalf("draft->awaiting_payment by system: %v", err)
	}
	if err := state.Booking.Can(d, awaiting, state.ActorAccount, ""); !errors.Is(err, state.ErrActorNotAllowed) {
		t.Fatalf("draft->awaiting_payment by account = %v, want ErrActorNotAllowed", err)
	}
	// Cancelling a paid booking requires staff + a reason.
	if err := state.Booking.Can(paid, cancelled, state.ActorAccount, "x"); !errors.Is(err, state.ErrActorNotAllowed) {
		t.Fatalf("paid->cancelled by account = %v, want ErrActorNotAllowed", err)
	}
	if err := state.Booking.Can(paid, cancelled, state.ActorStaff, ""); !errors.Is(err, state.ErrReasonRequired) {
		t.Fatalf("paid->cancelled staff no reason = %v, want ErrReasonRequired", err)
	}
	if err := state.Booking.Can(paid, cancelled, state.ActorStaff, "fraud"); err != nil {
		t.Fatalf("paid->cancelled staff with reason: %v", err)
	}
	// Nonsense transition.
	if err := state.Booking.Can(paid, d, state.ActorSystem, ""); !errors.Is(err, state.ErrInvalidTransition) {
		t.Fatalf("paid->draft = %v, want ErrInvalidTransition", err)
	}
}

func TestApplicationTransitionsAndReason(t *testing.T) {
	review := string(domain.AppStatusInternalReview)
	query := string(domain.AppStatusQueryRaisedInternal)

	// Raising an internal query requires staff + reason.
	if err := state.Application.Can(review, query, state.ActorStaff, ""); !errors.Is(err, state.ErrReasonRequired) {
		t.Fatalf("review->query no reason = %v, want ErrReasonRequired", err)
	}
	if err := state.Application.Can(review, query, state.ActorStaff, "need docs"); err != nil {
		t.Fatalf("review->query with reason: %v", err)
	}
	// Payment completion is a system transition.
	if err := state.Application.Can(string(domain.AppStatusPaymentPending), string(domain.AppStatusPaymentCompleted), state.ActorSystem, ""); err != nil {
		t.Fatalf("payment_pending->payment_completed by system: %v", err)
	}
}

func TestUserFacingMapping(t *testing.T) {
	cases := map[domain.ApplicationInternalStatus]domain.ApplicationUserFacingStatus{
		domain.AppStatusDraft:            domain.AppUserStatusDraft,
		domain.AppStatusPaymentCompleted: domain.AppUserStatusSubmitted,
		domain.AppStatusInternalReview:   domain.AppUserStatusProcessing,
		domain.AppStatusApproved:         domain.AppUserStatusDecision,
		domain.AppStatusRefundCompleted:  domain.AppUserStatusClosed,
	}
	for internal, want := range cases {
		if got := state.UserFacing(internal); got != want {
			t.Fatalf("UserFacing(%s) = %s, want %s", internal, got, want)
		}
	}
}

func TestPaymentTransitions(t *testing.T) {
	sys := state.ActorSystem
	ok := [][2]domain.PaymentStatus{
		{domain.PaymentStatusCreated, domain.PaymentStatusAttempted},
		{domain.PaymentStatusCreated, domain.PaymentStatusCaptured},
		{domain.PaymentStatusAttempted, domain.PaymentStatusCaptured},
		{domain.PaymentStatusCreated, domain.PaymentStatusFailed},
		{domain.PaymentStatusAttempted, domain.PaymentStatusFailed},
		{domain.PaymentStatusFailed, domain.PaymentStatusCaptured}, // late capture on a voided/expired order
		{domain.PaymentStatusCaptured, domain.PaymentStatusRefunded},
		{domain.PaymentStatusCaptured, domain.PaymentStatusPartiallyRefunded},
		{domain.PaymentStatusPartiallyRefunded, domain.PaymentStatusRefunded},
	}
	for _, tr := range ok {
		if err := state.Payment.Can(string(tr[0]), string(tr[1]), sys, ""); err != nil {
			t.Errorf("%s -> %s: %v", tr[0], tr[1], err)
		}
	}
	// A capture is never undone by a failure, and nothing leaves refunded.
	bad := [][2]domain.PaymentStatus{
		{domain.PaymentStatusCaptured, domain.PaymentStatusFailed},
		{domain.PaymentStatusCaptured, domain.PaymentStatusAttempted},
		{domain.PaymentStatusAttempted, domain.PaymentStatusCreated},
		{domain.PaymentStatusRefunded, domain.PaymentStatusCaptured},
		{domain.PaymentStatusFailed, domain.PaymentStatusAttempted},
	}
	for _, tr := range bad {
		if err := state.Payment.Can(string(tr[0]), string(tr[1]), sys, ""); !errors.Is(err, state.ErrInvalidTransition) {
			t.Errorf("%s -> %s = %v, want ErrInvalidTransition", tr[0], tr[1], err)
		}
	}
	if err := state.Payment.Can(string(domain.PaymentStatusCreated), string(domain.PaymentStatusCaptured), state.ActorAccount, ""); !errors.Is(err, state.ErrActorNotAllowed) {
		t.Errorf("account capture = %v, want ErrActorNotAllowed", err)
	}
}

func TestApplicationCancelBeforePayment(t *testing.T) {
	cancelled := string(domain.AppStatusCancelled)
	// The account withdraws a draft or an in-checkout application (D13).
	for _, from := range []domain.ApplicationInternalStatus{domain.AppStatusDraft, domain.AppStatusPaymentPending, domain.AppStatusDocumentsPending} {
		if err := state.Application.Can(string(from), cancelled, state.ActorAccount, ""); err != nil {
			t.Errorf("%s -> cancelled by account: %v", from, err)
		}
	}
	// After payment only staff may cancel, with a reason.
	if err := state.Application.Can(string(domain.AppStatusPaymentCompleted), cancelled, state.ActorAccount, "x"); !errors.Is(err, state.ErrActorNotAllowed) {
		t.Errorf("payment_completed -> cancelled by account = %v, want ErrActorNotAllowed", err)
	}
	if err := state.Application.Can(cancelled, string(domain.AppStatusDraft), state.ActorAccount, ""); !errors.Is(err, state.ErrInvalidTransition) {
		t.Errorf("cancelled -> draft = %v, want ErrInvalidTransition", err)
	}
}

func TestActiveStatusSets(t *testing.T) {
	in := func(set []domain.ApplicationInternalStatus, st domain.ApplicationInternalStatus) bool {
		for _, s := range set {
			if s == st {
				return true
			}
		}
		return false
	}
	// Pre-checkout and terminal states never block (T4, D13).
	for _, st := range []domain.ApplicationInternalStatus{
		domain.AppStatusDraft, domain.AppStatusDocumentsPending, domain.AppStatusVisaIssued,
		domain.AppStatusDelivered, domain.AppStatusClosed, domain.AppStatusCancelled,
		domain.AppStatusRejected, domain.AppStatusRefundInitiated, domain.AppStatusRefundCompleted,
	} {
		if in(state.CheckoutOrActiveStatuses, st) {
			t.Errorf("%s must not be in CheckoutOrActiveStatuses", st)
		}
	}
	if in(state.ActiveStatuses, domain.AppStatusPaymentPending) || !in(state.CheckoutOrActiveStatuses, domain.AppStatusPaymentPending) {
		t.Error("payment_pending must be in CheckoutOrActiveStatuses only")
	}
	for _, st := range state.ActiveStatuses {
		if !in(state.CheckoutOrActiveStatuses, st) {
			t.Errorf("%s in ActiveStatuses but not CheckoutOrActiveStatuses", st)
		}
	}
}
