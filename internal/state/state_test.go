package state_test

import (
	"errors"
	"testing"

	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/state"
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
