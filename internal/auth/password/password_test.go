package password_test

import (
	"testing"

	"github.com/hacker14398/stampr-backend/internal/auth/password"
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

func TestValidateRejectsOverlongPassword(t *testing.T) {
	long := "a1" + string(make([]byte, password.MaxBytes)) // 74 bytes
	if err := password.Validate(long); err == nil {
		t.Fatal("expected a password over 72 bytes to fail validation (bcrypt would 500)")
	}
}

func TestVerifyDummyAlwaysFalse(t *testing.T) {
	if password.VerifyDummy("anything1") {
		t.Fatal("VerifyDummy must never succeed")
	}
}
