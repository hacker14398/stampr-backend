package fieldcrypt_test

import (
	"bytes"
	"testing"

	"github.com/hacker14398/stampr-backend/internal/fieldcrypt"
)

func newCipher(t *testing.T) *fieldcrypt.AESCipher {
	t.Helper()
	c, err := fieldcrypt.NewAESCipher("test-encryption-secret", "test-blind-index-secret")
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	return c
}

func TestEncryptDecryptRoundtrip(t *testing.T) {
	c := newCipher(t)
	pt := []byte("A1234567")

	blob, err := c.Encrypt(pt)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if bytes.Equal(blob, pt) {
		t.Fatal("ciphertext equals plaintext")
	}

	got, err := c.Decrypt(blob)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if !bytes.Equal(got, pt) {
		t.Fatalf("roundtrip mismatch: got %q want %q", got, pt)
	}
}

func TestEncryptIsNonDeterministic(t *testing.T) {
	c := newCipher(t)
	pt := []byte("A1234567")

	a, _ := c.Encrypt(pt)
	b, _ := c.Encrypt(pt)
	if bytes.Equal(a, b) {
		t.Fatal("two encryptions of the same plaintext produced identical ciphertext")
	}
}

func TestBlindIndexIsDeterministic(t *testing.T) {
	c := newCipher(t)
	pt := []byte("A1234567")

	if !bytes.Equal(c.BlindIndex(pt), c.BlindIndex(pt)) {
		t.Fatal("blind index is not stable for equal plaintext")
	}
	if bytes.Equal(c.BlindIndex(pt), c.BlindIndex([]byte("B7654321"))) {
		t.Fatal("blind index collides for different plaintext")
	}
}

func TestDecryptRejectsTamperedAndVersion(t *testing.T) {
	c := newCipher(t)
	blob, _ := c.Encrypt([]byte("secret"))

	// Flip the version byte.
	bad := append([]byte(nil), blob...)
	bad[0] = 0x09
	if _, err := c.Decrypt(bad); err == nil {
		t.Fatal("expected error for unknown version byte")
	}

	// Tamper with the ciphertext body → GCM auth must fail.
	tampered := append([]byte(nil), blob...)
	tampered[len(tampered)-1] ^= 0xFF
	if _, err := c.Decrypt(tampered); err == nil {
		t.Fatal("expected auth failure for tampered ciphertext")
	}

	if _, err := c.Decrypt([]byte{0x01}); err == nil {
		t.Fatal("expected error for too-short ciphertext")
	}
}

func TestNewAESCipherRequiresSecrets(t *testing.T) {
	if _, err := fieldcrypt.NewAESCipher("", "x"); err == nil {
		t.Fatal("expected error for empty encryption secret")
	}
	if _, err := fieldcrypt.NewAESCipher("x", ""); err == nil {
		t.Fatal("expected error for empty blind-index secret")
	}
}
