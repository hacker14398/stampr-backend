package applicants_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers/applicants"
)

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
	h := applicants.NewHandler(nil)

	body := `{"first_name":"A","last_name":"B","date_of_birth":"1990-01-01","gender":"male","nationality":"IND"}`
	req := httptest.NewRequest(http.MethodPost, "/me/applicants", bytes.NewBufferString(body))
	rr := httptest.NewRecorder()
	h.Create(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeUnauthenticated) {
		t.Fatalf("code: %q", code)
	}
}

func TestCreateValidationFailed(t *testing.T) {
	h := applicants.NewHandler(nil)

	// Missing required fields + bad gender — fails before any service call.
	body := `{"first_name":"A","gender":"x"}`
	req := withSession(httptest.NewRequest(http.MethodPost, "/me/applicants", bytes.NewBufferString(body)))
	rr := httptest.NewRecorder()
	h.Create(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}

func TestListRequiresSession(t *testing.T) {
	h := applicants.NewHandler(nil)

	req := httptest.NewRequest(http.MethodGet, "/me/applicants", nil)
	rr := httptest.NewRecorder()
	h.List(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d", rr.Code)
	}
}

func TestGetInvalidID(t *testing.T) {
	h := applicants.NewHandler(nil)

	// With a session but no/invalid {id} route param → 400 before service call.
	req := withSession(httptest.NewRequest(http.MethodGet, "/me/applicants/not-a-uuid", nil))
	rr := httptest.NewRecorder()
	h.Get(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}

func TestDeleteRequiresSession(t *testing.T) {
	h := applicants.NewHandler(nil)

	req := httptest.NewRequest(http.MethodDelete, "/me/applicants/x", nil)
	rr := httptest.NewRecorder()
	h.Delete(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d", rr.Code)
	}
}
