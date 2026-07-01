// Package fieldcrypt provides reversible field-level encryption and a
// deterministic blind index for sensitive columns (e.g. passport numbers).
//
// The production scheme (spec §9) is KMS envelope encryption; this local
// AES-256-GCM implementation is the dev/test stand-in selected in
// internal/wiring, mirroring the SMS/email adapter pattern. Ciphertext carries a
// leading version byte so a future KMS scheme can be distinguished and migrated.
package fieldcrypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
)

// Cipher encrypts/decrypts field values and derives a blind index for equality
// lookups (uniqueness) without exposing or decrypting the stored ciphertext.
type Cipher interface {
	// Encrypt returns an opaque, version-tagged ciphertext blob for plaintext.
	Encrypt(plaintext []byte) ([]byte, error)
	// Decrypt reverses Encrypt.
	Decrypt(ciphertext []byte) ([]byte, error)
	// BlindIndex returns a deterministic keyed hash of plaintext, suitable for a
	// unique index. Equal plaintext yields an equal index; the index is not
	// reversible.
	BlindIndex(plaintext []byte) []byte
}

// versionAESGCM tags blobs produced by AESCipher. A KMS-backed Cipher would use
// a different version byte so the two can coexist during migration.
const versionAESGCM byte = 0x01

// AESCipher is a local AES-256-GCM Cipher. The encryption key is derived from
// the configured secret via SHA-256 (any-length secret → 32-byte key); the blind
// index uses a separate HMAC key so the two concerns never share key material.
type AESCipher struct {
	gcm      cipher.AEAD
	indexKey []byte
}

var _ Cipher = (*AESCipher)(nil)

// NewAESCipher builds an AESCipher from two secrets. Both must be non-empty.
func NewAESCipher(encryptionSecret, blindIndexSecret string) (*AESCipher, error) {
	if encryptionSecret == "" || blindIndexSecret == "" {
		return nil, errors.New("fieldcrypt: encryption and blind-index secrets are required")
	}
	keySum := sha256.Sum256([]byte(encryptionSecret))
	block, err := aes.NewCipher(keySum[:])
	if err != nil {
		return nil, fmt.Errorf("fieldcrypt: new cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("fieldcrypt: new gcm: %w", err)
	}
	return &AESCipher{gcm: gcm, indexKey: []byte(blindIndexSecret)}, nil
}

// Encrypt returns version || nonce || AES-GCM(seal).
func (c *AESCipher) Encrypt(plaintext []byte) ([]byte, error) {
	nonce := make([]byte, c.gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("fieldcrypt: nonce: %w", err)
	}
	sealed := c.gcm.Seal(nil, nonce, plaintext, nil)

	blob := make([]byte, 0, 1+len(nonce)+len(sealed))
	blob = append(blob, versionAESGCM)
	blob = append(blob, nonce...)
	blob = append(blob, sealed...)
	return blob, nil
}

// Decrypt reverses Encrypt and verifies the GCM tag.
func (c *AESCipher) Decrypt(blob []byte) ([]byte, error) {
	ns := c.gcm.NonceSize()
	if len(blob) < 1+ns {
		return nil, errors.New("fieldcrypt: ciphertext too short")
	}
	if blob[0] != versionAESGCM {
		return nil, fmt.Errorf("fieldcrypt: unknown ciphertext version %d", blob[0])
	}
	nonce := blob[1 : 1+ns]
	sealed := blob[1+ns:]
	plaintext, err := c.gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return nil, fmt.Errorf("fieldcrypt: open: %w", err)
	}
	return plaintext, nil
}

// BlindIndex returns HMAC-SHA256(indexKey, plaintext).
func (c *AESCipher) BlindIndex(plaintext []byte) []byte {
	mac := hmac.New(sha256.New, c.indexKey)
	mac.Write(plaintext)
	return mac.Sum(nil)
}
