package response_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/response"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

func TestWriteErrorEnvelope(t *testing.T) {
	w := httptest.NewRecorder()
	err := apierr.ValidationFailed("request validation failed", []apierr.FieldDetail{
		{Field: "phone", Issue: "is required"},
	})
	response.WriteError(w, "req-123", err)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status: got %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type: %q", ct)
	}

	var body response.ErrorBody
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Error.Code != "validation_failed" {
		t.Fatalf("code: %q", body.Error.Code)
	}
	if body.Error.RequestID != "req-123" {
		t.Fatalf("request_id: %q", body.Error.RequestID)
	}
	if len(body.Error.Details) != 1 || body.Error.Details[0].Field != "phone" {
		t.Fatalf("details: %+v", body.Error.Details)
	}
}

func TestWriteMappedErrorFromRepo(t *testing.T) {
	w := httptest.NewRecorder()
	response.WriteMappedError(w, "req-abc", repo.ErrConflict)

	if w.Code != http.StatusConflict {
		t.Fatalf("status: %d", w.Code)
	}
	var body response.ErrorBody
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Error.Code != "conflict" || body.Error.RequestID != "req-abc" {
		t.Fatalf("body: %+v", body)
	}
}

func TestWriteJSON(t *testing.T) {
	w := httptest.NewRecorder()
	response.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d", w.Code)
	}
}
