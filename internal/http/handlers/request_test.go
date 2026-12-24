package handlers_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
	"github.com/hacker14398/stampr-backend/internal/http/response"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

type signupDTO struct {
	Email string `json:"email" validate:"required,email"`
	Phone string `json:"phone" validate:"required"`
}

func TestDecodeAndValidateSuccess(t *testing.T) {
	body := `{"email":"user@example.com","phone":"+919876543210"}`
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
	var dst signupDTO
	if err := handlers.DecodeAndValidate(r, &dst); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if dst.Email != "user@example.com" {
		t.Fatalf("email: %q", dst.Email)
	}
}

func TestDecodeJSONRejectsUnknownFields(t *testing.T) {
	body := `{"email":"user@example.com","phone":"+91","extra":true}`
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
	var dst signupDTO
	err := handlers.DecodeJSON(r, &dst)
	if err == nil {
		t.Fatal("expected unknown field error")
	}
	if !apierr.Is(err, apierr.CodeValidationFailed) {
		t.Fatalf("code: %v", err)
	}
}

func TestDecodeJSONRejectsTrailingJSON(t *testing.T) {
	body := `{"email":"a@b.com","phone":"+91"}{}`
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
	var dst signupDTO
	if err := handlers.DecodeJSON(r, &dst); err == nil {
		t.Fatal("expected trailing JSON error")
	}
}

func TestWriteErrorIncludesRequestID(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set(middleware.RequestIDHeader, "trace-42")

	handler := middleware.RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.WriteError(w, r, repo.ErrNotFound)
	}))
	handler.ServeHTTP(w, r)

	var body response.ErrorBody
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Error.Code != "not_found" {
		t.Fatalf("code: %q", body.Error.Code)
	}
	if body.Error.RequestID != "trace-42" {
		t.Fatalf("request_id: %q", body.Error.RequestID)
	}
}

func TestDecodeAndValidateFieldErrors(t *testing.T) {
	body := `{"email":"not-an-email","phone":""}`
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
	var dst signupDTO
	err := handlers.DecodeAndValidate(r, &dst)
	if err == nil {
		t.Fatal("expected validation error")
	}
	var api *apierr.Error
	if !errors.As(err, &api) || len(api.Details) < 2 {
		t.Fatalf("details: %+v", api.Details)
	}
}
