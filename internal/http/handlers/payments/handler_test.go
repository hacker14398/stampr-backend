package payments_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers/payments"
	"github.com/hacker14398/stampr-backend/internal/payment"
	paymentfake "github.com/hacker14398/stampr-backend/internal/payment/fake"
)

// newHandler builds a handler over a fake gateway with nil repos. Every case
// here fails before any repo access (session/validation/idempotency-key checks
// and invalid-signature webhooks), so the nil repos are never touched.
func newHandler() *payments.Handler {
	gw := paymentfake.New(slog.New(slog.NewTextHandler(io.Discard, nil)))
	return payments.NewHandler(payment.NewService(nil, nil, gw, nil))
}

func paymentRouter() http.Handler { return newHandler().Routes() }
func webhookRouter() http.Handler { return newHandler().WebhookRoutes() }

func withSession(req *http.Request) *http.Request {
	ctx := session.WithSession(req.Context(), &session.Session{ID: "sess", AccountID: uuid.New()})
	return req.WithContext(ctx)
}

func errorCode(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	var resp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp.Error.Code
}

func TestCreateOrderRequiresSession(t *testing.T) {
	body := `{"booking_id":"` + uuid.New().String() + `"}`
	req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(body))
	req.Header.Set("Idempotency-Key", "k1")
	rr := httptest.NewRecorder()
	paymentRouter().ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeUnauthenticated) {
		t.Fatalf("code: %q", code)
	}
}

func TestCreateOrderValidationFailed(t *testing.T) {
	// Missing booking_id → fails validation before the service.
	req := withSession(httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{}`)))
	req.Header.Set("Idempotency-Key", "k1")
	rr := httptest.NewRecorder()
	paymentRouter().ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}

func TestCreateOrderMissingIdempotencyKey(t *testing.T) {
	// Valid session + body but no Idempotency-Key header → 400 from the service.
	body := `{"booking_id":"` + uuid.New().String() + `"}`
	req := withSession(httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(body)))
	rr := httptest.NewRecorder()
	paymentRouter().ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}

func TestVerifyRequiresSession(t *testing.T) {
	body := `{"razorpay_order_id":"o","razorpay_payment_id":"p","razorpay_signature":"s"}`
	req := httptest.NewRequest(http.MethodPost, "/verify", strings.NewReader(body))
	rr := httptest.NewRecorder()
	paymentRouter().ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d", rr.Code)
	}
}

func TestWebhookInvalidSignatureReturns200(t *testing.T) {
	// A forged/misconfigured signature is acknowledged with 200 and not processed.
	body := `{"event":"payment.captured","payload":{"payment":{"entity":{"id":"pay_1","order_id":"order_1"}}}}`
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("X-Razorpay-Signature", "not-a-valid-signature")
	req.Header.Set("X-Razorpay-Event-Id", "evt_1")
	rr := httptest.NewRecorder()
	webhookRouter().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
}
