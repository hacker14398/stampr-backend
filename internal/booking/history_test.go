package booking

import (
	"testing"
	"time"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

func TestCollapseHistory(t *testing.T) {
	t0 := time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	rows := []domain.ApplicationStateChange{
		{ToState: domain.AppStatusDraft, ChangedAt: at(0)},
		{ToState: domain.AppStatusPaymentPending, ChangedAt: at(1)}, // still draft for the user
		{ToState: domain.AppStatusDraft, ChangedAt: at(2)},
		{ToState: domain.AppStatusPaymentPending, ChangedAt: at(3)},
		{ToState: domain.AppStatusPaymentCompleted, ChangedAt: at(4)},
		{ToState: domain.AppStatusInternalReview, ChangedAt: at(5)},
		{ToState: domain.AppStatusOnHold, ChangedAt: at(6)}, // processing too
		{ToState: domain.AppStatusInternalReview, ChangedAt: at(7)},
		{ToState: domain.AppStatusDecisionReceived, ChangedAt: at(8)},
		{ToState: domain.AppStatusApproved, ChangedAt: at(9)},
	}
	got := collapseHistory(rows)
	want := []StatusChange{
		{domain.AppUserStatusDraft, at(0)},
		{domain.AppUserStatusSubmitted, at(4)},
		{domain.AppUserStatusProcessing, at(5)},
		{domain.AppUserStatusDecision, at(9)},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("[%d] got %+v, want %+v", i, got[i], want[i])
		}
	}
	if out := collapseHistory(nil); out == nil || len(out) != 0 {
		t.Fatalf("empty input should give empty non-nil slice, got %#v", out)
	}
}
