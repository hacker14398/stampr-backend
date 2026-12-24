package apierr_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

func TestMapRepoErrors(t *testing.T) {
	if got := apierr.Map(repo.ErrNotFound); got.Code != apierr.CodeNotFound || got.Status != http.StatusNotFound {
		t.Fatalf("not found: %+v", got)
	}
	if got := apierr.Map(repo.ErrConflict); got.Code != apierr.CodeConflict || got.Status != http.StatusConflict {
		t.Fatalf("conflict: %+v", got)
	}
	wrapped := errors.New("db timeout")
	if got := apierr.Map(wrapped); got.Code != apierr.CodeInternal || got.Status != http.StatusInternalServerError {
		t.Fatalf("internal: %+v", got)
	}
	if got := apierr.Map(nil); got != nil {
		t.Fatalf("nil: %+v", got)
	}
}

func TestMapPassesThroughAPIError(t *testing.T) {
	orig := apierr.Forbidden("nope")
	if got := apierr.Map(orig); got != orig {
		t.Fatalf("pass-through failed")
	}
}

func TestValidationFailedIncludesDetails(t *testing.T) {
	err := apierr.ValidationFailed("bad input", []apierr.FieldDetail{{Field: "phone", Issue: "is required"}})
	if err.Status != http.StatusBadRequest || err.Code != apierr.CodeValidationFailed {
		t.Fatalf("unexpected error: %+v", err)
	}
	if len(err.Details) != 1 || err.Details[0].Field != "phone" {
		t.Fatalf("details: %+v", err.Details)
	}
}

func TestIs(t *testing.T) {
	err := apierr.NotFound("")
	if !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatal("expected Is to match not_found")
	}
	if apierr.Is(err, apierr.CodeConflict) {
		t.Fatal("expected Is to reject conflict")
	}
}

func TestCanonicalCodeStatuses(t *testing.T) {
	cases := []struct {
		code   apierr.Code
		status int
	}{
		{apierr.CodeValidationFailed, http.StatusBadRequest},
		{apierr.CodeUnauthenticated, http.StatusUnauthorized},
		{apierr.CodeInvalidRefreshToken, http.StatusUnauthorized},
		{apierr.CodeForbidden, http.StatusForbidden},
		{apierr.CodeOriginNotAllowed, http.StatusForbidden},
		{apierr.CodeNotFound, http.StatusNotFound},
		{apierr.CodeMethodNotAllowed, http.StatusMethodNotAllowed},
		{apierr.CodeConflict, http.StatusConflict},
		{apierr.CodeIdempotencyKeyReplay, http.StatusConflict},
		{apierr.CodeRateLimited, http.StatusTooManyRequests},
		{apierr.CodeDependencyFailure, http.StatusBadGateway},
		{apierr.CodeInternal, http.StatusInternalServerError},
	}
	for _, tc := range cases {
		err := &apierr.Error{Code: tc.code, Message: "x", Status: tc.status}
		apierr.AssertCodeStatus(err.Code, err.Status)
	}
}

func TestInvalidRefreshToken(t *testing.T) {
	e := apierr.InvalidRefreshToken("")
	if e.Status != http.StatusUnauthorized || e.Code != apierr.CodeInvalidRefreshToken || e.Message == "" {
		t.Fatalf("invalid_refresh_token: %+v", e)
	}
	apierr.AssertCodeStatus(e.Code, e.Status)
}

func TestOriginNotAllowedAndMethodNotAllowed(t *testing.T) {
	if e := apierr.OriginNotAllowed(""); e.Status != http.StatusForbidden || e.Code != apierr.CodeOriginNotAllowed {
		t.Fatalf("origin_not_allowed: %+v", e)
	}
	if e := apierr.MethodNotAllowed(); e.Status != http.StatusMethodNotAllowed || e.Code != apierr.CodeMethodNotAllowed {
		t.Fatalf("method_not_allowed: %+v", e)
	}
}
