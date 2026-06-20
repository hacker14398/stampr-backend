package password_test

import (
	"testing"

	"github.com/itachi47/stampr-backend/internal/auth/password"
)

func TestHashAndVerify(t *testing.T) {
	hash, err := password.Hash("secret1a")
	if err != nil {
		t.Fatal(err)
	}
	if !password.Verify(hash, "secret1a") {
		t.Fatal("expected verify to succeed")
	}
	if password.Verify(hash, "wrong") {
		t.Fatal("expected verify to fail")
	}
}

func TestValidate(t *testing.T) {
	if err := password.Validate("short1"); err == nil {
		t.Fatal("expected short password to fail")
	}
	if err := password.Validate("allletters"); err == nil {
		t.Fatal("expected missing digit to fail")
	}
	if err := password.Validate("12345678"); err == nil {
		t.Fatal("expected missing letter to fail")
	}
	if err := password.Validate("validpass1"); err != nil {
		t.Fatalf("expected valid password: %v", err)
	}
}
