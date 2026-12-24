package payment_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/payment"
	paymentfake "github.com/hacker14398/stampr-backend/internal/payment/fake"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

// memPayments is an in-memory repo.PaymentRepo covering the webhook path.
// Methods it does not override panic via the nil embedded interface.
type memPayments struct {
	repo.PaymentRepo
	events      map[string]*domain.WebhookEvent
	captureErrs []error // returned by successive RecordCapture calls; nil = success
	captures    []domain.GatewayPayment
}

func newMemPayments() *memPayments {
	return &memPayments{events: map[string]*domain.WebhookEvent{}}
}

func (m *memPayments) byID(id uuid.UUID) *domain.WebhookEvent {
	for _, e := range m.events {
		if e.ID == id {
			return e
		}
	}
	return nil
}

func (m *memPayments) InsertWebhookEvent(_ context.Context, e *domain.WebhookEvent) (bool, error) {
	if got, ok := m.events[e.ExternalEventID]; ok {
		e.ID, e.ProcessedAt, e.ProcessingError, e.ProcessingAttempts = got.ID, got.ProcessedAt, got.ProcessingError, got.ProcessingAttempts
		return false, nil
	}
	stored := *e
	stored.ID = uuid.New()
	m.events[e.ExternalEventID] = &stored
	e.ID = stored.ID
	return true, nil
}

func (m *memPayments) RecordWebhookAttempt(_ context.Context, id uuid.UUID) error {
	m.byID(id).ProcessingAttempts++
	return nil
}

func (m *memPayments) MarkWebhookProcessed(_ context.Context, id uuid.UUID) error {
	e := m.byID(id)
	now := time.Now()
	e.ProcessedAt, e.ProcessingError = &now, nil
	return nil
}

func (m *memPayments) MarkWebhookFailed(_ context.Context, id uuid.UUID, msg string) error {
	if e := m.byID(id); e.ProcessedAt == nil {
		e.ProcessingError = &msg
	}
	return nil
}

func (m *memPayments) RecordCapture(_ context.Context, gp domain.GatewayPayment) (domain.CaptureResult, error) {
	call := len(m.captures)
	m.captures = append(m.captures, gp)
	if call < len(m.captureErrs) && m.captureErrs[call] != nil {
		return domain.CaptureResult{}, m.captureErrs[call]
	}
	return domain.CaptureResult{Outcome: domain.CaptureApplied}, nil
}

func quietService(p repo.PaymentRepo) *payment.Service {
	return payment.NewService(p, nil, paymentfake.New(nil), slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// TestHandleWebhookRetriesFailedEvent (C2): processed_at is set only on
// success, the error and attempt count are kept, and a redelivery of an
// unprocessed event is processed again.
func TestHandleWebhookRetriesFailedEvent(t *testing.T) {
	mem := newMemPayments()
	mem.captureErrs = []error{errors.New("db: connection reset")}
	svc := quietService(mem)
	body := []byte(`{"event":"payment.captured","payload":{"payment":{"entity":{"id":"pay_1","order_id":"order_1","amount":100,"currency":"INR"}}}}`)
	sig := paymentfake.SignWebhook(body)

	if err := svc.HandleWebhook(context.Background(), body, sig, "evt_1"); err == nil {
		t.Fatal("first delivery: want a retryable error")
	}
	ev := mem.events["evt_1"]
	if ev.ProcessedAt != nil || ev.ProcessingError == nil || ev.ProcessingAttempts != 1 {
		t.Fatalf("after failure: processed=%v error=%v attempts=%d", ev.ProcessedAt, ev.ProcessingError, ev.ProcessingAttempts)
	}

	if err := svc.HandleWebhook(context.Background(), body, sig, "evt_1"); err != nil {
		t.Fatalf("redelivery: %v", err)
	}
	if ev.ProcessedAt == nil || ev.ProcessingError != nil || ev.ProcessingAttempts != 2 {
		t.Fatalf("after redelivery: processed=%v error=%v attempts=%d", ev.ProcessedAt, ev.ProcessingError, ev.ProcessingAttempts)
	}
	if len(mem.captures) != 2 || mem.captures[1].AmountPaise != 100 || mem.captures[1].Currency != "INR" {
		t.Fatalf("captures = %+v", mem.captures)
	}

	// Once processed, a further delivery is a duplicate and is not reapplied.
	if err := svc.HandleWebhook(context.Background(), body, sig, "evt_1"); err != nil {
		t.Fatalf("duplicate: %v", err)
	}
	if len(mem.captures) != 2 || ev.ProcessingAttempts != 2 {
		t.Fatalf("duplicate was reprocessed: captures=%d attempts=%d", len(mem.captures), ev.ProcessingAttempts)
	}
}

// TestHandleWebhookPermanentErrorAcknowledged: a payload a redelivery cannot
// fix is recorded as failed but acknowledged (no provider retry storm).
func TestHandleWebhookPermanentErrorAcknowledged(t *testing.T) {
	mem := newMemPayments()
	svc := quietService(mem)
	body := []byte(`{"event":"payment.captured","payload":{"payment":{"entity":{"id":"pay_1"}}}}`)

	if err := svc.HandleWebhook(context.Background(), body, paymentfake.SignWebhook(body), "evt_bad"); err != nil {
		t.Fatalf("permanent failure should be acknowledged, got %v", err)
	}
	ev := mem.events["evt_bad"]
	if ev.ProcessedAt != nil || ev.ProcessingError == nil {
		t.Fatalf("event: processed=%v error=%v; want unprocessed with error", ev.ProcessedAt, ev.ProcessingError)
	}
	if len(mem.captures) != 0 {
		t.Fatal("malformed capture was applied")
	}
}
