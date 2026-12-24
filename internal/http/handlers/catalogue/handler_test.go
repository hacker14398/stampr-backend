package catalogue_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers/catalogue"
)

// These cases all fail before any service call, so a nil-service handler is fine.
func newRouter() http.Handler {
	return catalogue.NewHandler(nil).Routes()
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

func do(method, target, body string) *httptest.ResponseRecorder {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	rr := httptest.NewRecorder()
	newRouter().ServeHTTP(rr, r)
	return rr
}

func TestSuggestRequiresQuery(t *testing.T) {
	rr := do(http.MethodGet, "/suggest", "")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}

func TestGetDestinationInvalidCountryCode(t *testing.T) {
	rr := do(http.MethodGet, "/XX", "")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}

func TestQuoteInvalidCountryCode(t *testing.T) {
	rr := do(http.MethodPost, "/12/visa-types/tourist/quote",
		`{"processing_speed":"normal","applicants":[{"age_band":"adult"}]}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
}

func TestQuoteBadProcessingSpeed(t *testing.T) {
	rr := do(http.MethodPost, "/FRA/visa-types/tourist/quote",
		`{"processing_speed":"warp","applicants":[{"age_band":"adult"}]}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}

func TestQuoteBadAgeBand(t *testing.T) {
	rr := do(http.MethodPost, "/FRA/visa-types/tourist/quote",
		`{"processing_speed":"normal","applicants":[{"age_band":"teen"}]}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
}

func TestQuoteEmptyApplicants(t *testing.T) {
	rr := do(http.MethodPost, "/FRA/visa-types/tourist/quote",
		`{"processing_speed":"normal","applicants":[]}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
}
