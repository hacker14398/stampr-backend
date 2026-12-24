package wiring

import (
	"github.com/hacker14398/stampr-backend/internal/config"
	"github.com/hacker14398/stampr-backend/internal/fieldcrypt"
)

// FieldCipher builds the field-level encryption cipher. Today this is always the
// local AES adapter; a KMS-backed Cipher is selected here when it lands (ADR-005).
func FieldCipher(cfg *config.Config) (fieldcrypt.Cipher, error) {
	return fieldcrypt.NewAESCipher(cfg.FieldEncryptionKey, cfg.BlindIndexKey)
}
