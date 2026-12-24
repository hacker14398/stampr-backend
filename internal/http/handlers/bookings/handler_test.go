package bookings_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers/bookings"
)

// All cases fail before any service call, so a nil-service handler is fine.
func bookingRouter() http.Handler { return bookings.NewHandler(nil).BookingRoutes() }
func applicationRouter() http.Handler {
	return bookings.NewHandler(nil).ApplicationRoutes()
}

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

func TestCreateRequiresSession(t *testing.T) {
	body := `{"destination_country_code":"FRA","visa_type_id":"3aacdaa4-92ef-44c1-867d-40a5dab88a9d","processing_speed":"normal","applicant_ids":["b36e1cb8-1e54-4fa5-bf53-9e3ffc8cd7f8"]}`
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	rr := httptest.NewRecorder()
	bookingRouter().ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeUnauthenticated) {
		t.Fatalf("code: %q", code)
	}
}

func TestCreateValidationFailed(t *testing.T) {
	// Missing required fields → fails validation before the service.
	req := withSession(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`)))
	rr := httptest.NewRecorder()
	bookingRouter().ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}

func TestCreateEmptyApplicants(t *testing.T) {
	body := `{"destination_country_code":"FRA","visa_type_id":"3aacdaa4-92ef-44c1-867d-40a5dab88a9d","processing_speed":"normal","applicant_ids":[]}`
	req := withSession(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	rr := httptest.NewRecorder()
	bookingRouter().ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
}

func TestListRequiresSession(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rr := httptest.NewRecorder()
	bookingRouter().ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d", rr.Code)
	}
}

func TestGetInvalidID(t *testing.T) {
	req := withSession(httptest.NewRequest(http.MethodGet, "/not-a-uuid", nil))
	rr := httptest.NewRecorder()
	bookingRouter().ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}

func TestGetApplicationRequiresSession(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/"+uuid.New().String(), nil)
	rr := httptest.NewRecorder()
	applicationRouter().ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d", rr.Code)
	}
}

func TestApplicationReadsRequireSession(t *testing.T) {
	for _, path := range []string{"/status-history", "/preview"} {
		req := httptest.NewRequest(http.MethodGet, "/"+uuid.New().String()+path, nil)
		rr := httptest.NewRecorder()
		applicationRouter().ServeHTTP(rr, req)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("%s status: %d", path, rr.Code)
		}
	}
}

func TestApplicationReadsRejectInvalidID(t *testing.T) {
	for _, path := range []string{"/status-history", "/preview"} {
		req := withSession(httptest.NewRequest(http.MethodGet, "/not-a-uuid"+path, nil))
		rr := httptest.NewRecorder()
		applicationRouter().ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("%s status: %d", path, rr.Code)
		}
		if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
			t.Fatalf("%s code: %q", path, code)
		}
	}
}
