package validate_test

import (
	"errors"
	"testing"

	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/validate"
)

type sample struct {
	Email string `json:"email" validate:"required,email"`
	Phone string `json:"phone" validate:"required"`
}

func TestStructValid(t *testing.T) {
	if err := validate.Struct(sample{Email: "a@b.com", Phone: "+919876543210"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStructInvalid(t *testing.T) {
	err := validate.Struct(sample{})
	if err == nil {
		t.Fatal("expected validation error")
	}
	if !apierr.Is(err, apierr.CodeValidationFailed) {
		t.Fatalf("code: %v", err)
	}
	var api *apierr.Error
	if !errors.As(err, &api) || len(api.Details) < 2 {
		t.Fatalf("expected multiple details, got %+v", api.Details)
	}
	if api.Details[0].Field != "email" {
		t.Fatalf("field name: %+v", api.Details)
	}
}
