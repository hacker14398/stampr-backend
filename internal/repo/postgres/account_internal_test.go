package postgres

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hacker14398/stampr-backend/internal/repo"
)

func TestMapWriteErr(t *testing.T) {
	if got := mapWriteErr(&pgconn.PgError{Code: "23505"}); !errors.Is(got, repo.ErrConflict) {
		t.Errorf("unique_violation: got %v, want ErrConflict", got)
	}
	if got := mapWriteErr(&pgconn.PgError{Code: "23514"}); errors.Is(got, repo.ErrConflict) {
		t.Errorf("check_violation must not map to ErrConflict")
	}
	generic := errors.New("boom")
	if got := mapWriteErr(generic); !errors.Is(got, generic) {
		t.Errorf("generic error must pass through, got %v", got)
	}
}

func TestMarshalAddress(t *testing.T) {
	if got, err := marshalAddress(nil); err != nil || got != nil {
		t.Errorf("nil map: got %v, %v; want nil, nil", got, err)
	}
	if got, err := marshalAddress(map[string]any{}); err != nil || got != nil {
		t.Errorf("empty map: got %v, %v; want nil, nil", got, err)
	}
	got, err := marshalAddress(map[string]any{"city": "Bhiwadi"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == nil || *got != `{"city":"Bhiwadi"}` {
		t.Errorf(`got %v, want {"city":"Bhiwadi"}`, got)
	}
}
