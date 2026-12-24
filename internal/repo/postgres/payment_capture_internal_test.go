package postgres

import (
	"testing"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// TestDecideCapture covers every way a captured attempt can meet its order and
// booking (review C1, H1, M6).
func TestDecideCapture(t *testing.T) {
	const (
		created   = domain.PaymentStatusCreated
		attempted = domain.PaymentStatusAttempted
		captured  = domain.PaymentStatusCaptured
		failed    = domain.PaymentStatusFailed
		refunded  = domain.PaymentStatusRefunded

		draft     = domain.BookingStatusDraft
		awaiting  = domain.BookingStatusAwaitingPayment
		paid      = domain.BookingStatusPaid
		cancelled = domain.BookingStatusCancelled
		closed    = domain.BookingStatusClosed
	)
	match := captureFacts{amountMatches: true, bookingTotalMatches: true}
	with := func(p domain.PaymentStatus, b domain.BookingStatus, mod func(*captureFacts)) captureFacts {
		f := match
		f.paymentStatus, f.bookingStatus = p, b
		if mod != nil {
			mod(&f)
		}
		return f
	}
	cases := []struct {
		name      string
		facts     captureFacts
		outcome   domain.CaptureOutcome
		paymentTo domain.PaymentStatus
		markPaid  bool
		flag      domain.PaymentAttemptFlag
	}{
		{"open order pays awaiting booking", with(created, awaiting, nil), domain.CaptureApplied, captured, true, ""},
		{"retry after failed attempt pays", with(attempted, awaiting, nil), domain.CaptureApplied, captured, true, ""},
		{"capture on expired order, unchanged draft, pays", with(failed, draft, nil), domain.CaptureApplied, captured, true, ""},
		{"capture on an expired order while the booking awaits a newer one pays", with(failed, awaiting, nil), domain.CaptureApplied, captured, true, ""},
		{"cancelled booking flags refund", with(failed, cancelled, nil), domain.CaptureRefundRequired, captured, false, domain.PaymentFlagRefundRequired},
		{"booking already paid flags refund", with(failed, paid, nil), domain.CaptureRefundRequired, captured, false, domain.PaymentFlagRefundRequired},
		{"closed booking flags refund", with(attempted, closed, nil), domain.CaptureRefundRequired, captured, false, domain.PaymentFlagRefundRequired},
		{"re-priced draft flags refund", with(failed, draft, func(f *captureFacts) { f.bookingTotalMatches = false }),
			domain.CaptureRefundRequired, captured, false, domain.PaymentFlagRefundRequired},
		{"draft whose applicant is in checkout elsewhere flags refund", with(failed, draft, func(f *captureFacts) { f.applicantsBusy = true }),
			domain.CaptureRefundRequired, captured, false, domain.PaymentFlagRefundRequired},
		{"second capture on captured order flags refund", with(captured, paid, nil), domain.CaptureRefundRequired, "", false, domain.PaymentFlagRefundRequired},
		{"capture on refunded order flags refund", with(refunded, paid, nil), domain.CaptureRefundRequired, "", false, domain.PaymentFlagRefundRequired},
		{"amount mismatch on new order: not paid, order attempted", with(created, awaiting, func(f *captureFacts) { f.amountMatches = false }),
			domain.CaptureAmountMismatch, attempted, false, domain.PaymentFlagAmountMismatch},
		{"amount mismatch on attempted order: unchanged", with(attempted, awaiting, func(f *captureFacts) { f.amountMatches = false }),
			domain.CaptureAmountMismatch, "", false, domain.PaymentFlagAmountMismatch},
		{"amount mismatch on cancelled booking", with(failed, cancelled, func(f *captureFacts) { f.amountMatches = false }),
			domain.CaptureAmountMismatch, "", false, domain.PaymentFlagAmountMismatch},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := decideCapture(c.facts)
			if d.outcome != c.outcome || d.paymentTo != c.paymentTo || d.markPaid != c.markPaid || d.flag != c.flag {
				t.Fatalf("got %+v; want outcome=%s paymentTo=%q markPaid=%v flag=%q", d, c.outcome, c.paymentTo, c.markPaid, c.flag)
			}
			if (d.flag != "") != (d.reason != "") {
				t.Fatalf("flag %q with reason %q", d.flag, d.reason)
			}
		})
	}
}
