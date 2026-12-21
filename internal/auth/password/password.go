// Package password provides bcrypt hashing for account credentials (spec §09.2).
package password

import (
	"fmt"
	"sync"
	"unicode"

	"golang.org/x/crypto/bcrypt"
)

const cost = 12

// MaxBytes is bcrypt's input limit. golang.org/x/crypto/bcrypt refuses longer
// input (it does not truncate), so Validate rejects it as a 400 instead of
// letting Hash fail with a 500.
const MaxBytes = 72

// Hash returns a bcrypt hash of password (cost 12).
func Hash(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Verify reports whether password matches hash.
func Verify(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// dummyHash is a real cost-12 hash of a random-looking constant, computed once.
var dummyHash = sync.OnceValue(func() string {
	h, err := bcrypt.GenerateFromPassword([]byte("stampr-timing-equaliser-not-a-password-7f3a"), cost)
	if err != nil {
		panic(fmt.Sprintf("password: dummy hash: %v", err))
	}
	return string(h)
})

// VerifyDummy spends the same time as Verify on a real account and always
// reports false. Login calls it for unknown emails so response time does not
// reveal whether an email is registered (M4).
func VerifyDummy(password string) bool {
	_ = bcrypt.CompareHashAndPassword([]byte(dummyHash()), []byte(password))
	return false
}

// Validate enforces the v1 password rules: 8 to 72 bytes with at least one
// letter and one digit.
func Validate(password string) error {
	if len(password) < 8 {
		return fmt.Errorf("password must be at least 8 characters")
	}
	if len(password) > MaxBytes {
		return fmt.Errorf("password must be at most %d bytes", MaxBytes)
	}
	var hasLetter, hasDigit bool
	for _, r := range password {
		switch {
		case unicode.IsLetter(r):
			hasLetter = true
		case unicode.IsDigit(r):
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return fmt.Errorf("password must contain at least one letter and one number")
	}
	return nil
}
