// Package otp implements OTP issuance and verification. It depends on
// repo.OTPRepo for persistence and sms.Provider for delivery — never on a
// concrete SMS vendor.
package otp

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/http/apierr"
	"github.com/itachi47/stampr-backend/internal/notify/template"
	"github.com/itachi47/stampr-backend/internal/repo"
	"github.com/itachi47/stampr-backend/internal/sms"
)

const (
	defaultTTL       = 10 * time.Minute
	defaultMaxTries  = 5
	bcryptCost       = 10
	codeDigits       = 6
)

// Service issues and verifies phone OTPs.
type Service struct {
	repo repo.OTPRepo
	sms  sms.Provider
	ttl  time.Duration
}

// NewService returns an OTP service wired with storage and an SMS adapter.
func NewService(otpRepo repo.OTPRepo, smsProvider sms.Provider) *Service {
	return &Service{
		repo: otpRepo,
		sms:  smsProvider,
		ttl:  defaultTTL,
	}
}

// Issue invalidates any prior active OTP for the phone+purpose, stores a new
// hashed code, and sends it via the configured SMS provider.
func (s *Service) Issue(ctx context.Context, phone string, purpose domain.OTPPurpose, accountID *uuid.UUID) error {
	code, err := generateCode()
	if err != nil {
		return fmt.Errorf("generate otp: %w", err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(code), bcryptCost)
	if err != nil {
		return fmt.Errorf("hash otp: %w", err)
	}

	now := time.Now().UTC()
	if err := s.repo.InvalidateActive(ctx, phone, purpose, now); err != nil {
		return err
	}

	row := &domain.OTPCode{
		AccountID:   accountID,
		Phone:       phone,
		Purpose:     purpose,
		CodeHash:    string(hash),
		MaxAttempts: defaultMaxTries,
		ExpiresAt:   now.Add(s.ttl),
	}
	if err := s.repo.Create(ctx, row); err != nil {
		return err
	}

	tmpl, err := otpTemplateKey(purpose)
	if err != nil {
		return err
	}
	if _, err := s.sms.SendOTP(ctx, sms.E164Phone(phone), code, tmpl); err != nil {
		return mapSMSErr(err)
	}
	return nil
}

// Verify checks code against the active OTP for phone+purpose and consumes it
// on success.
func (s *Service) Verify(ctx context.Context, phone string, purpose domain.OTPPurpose, code string) error {
	row, err := s.repo.GetActive(ctx, phone, purpose)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return apierr.NotFound("no active OTP for this phone")
		}
		return err
	}

	if err := bcrypt.CompareHashAndPassword([]byte(row.CodeHash), []byte(code)); err != nil {
		_ = s.repo.IncrementAttempts(ctx, row.ID)
		if row.Attempts+1 >= row.MaxAttempts {
			return apierr.ValidationFailed("too many incorrect attempts", nil)
		}
		return apierr.ValidationFailed("invalid OTP code", nil)
	}

	if err := s.repo.Consume(ctx, row.ID, time.Now().UTC()); err != nil {
		return err
	}
	return nil
}

func generateCode() (string, error) {
	const digits = "0123456789"
	var out [codeDigits]byte
	for i := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(digits))))
		if err != nil {
			return "", err
		}
		out[i] = digits[n.Int64()]
	}
	return string(out[:]), nil
}

func otpTemplateKey(purpose domain.OTPPurpose) (template.Key, error) {
	switch purpose {
	case domain.OTPPurposeSignup:
		return template.OTPSignup, nil
	case domain.OTPPurposePasswordChange:
		return template.OTPPasswordChange, nil
	default:
		return "", fmt.Errorf("unknown otp purpose %q", purpose)
	}
}

func mapSMSErr(err error) error {
	switch {
	case errors.Is(err, sms.ErrInvalidPhone):
		return apierr.ValidationFailed("invalid phone number", []apierr.FieldDetail{{Field: "phone", Issue: "must be E.164"}})
	case errors.Is(err, sms.ErrRateLimited):
		return apierr.ValidationFailed("OTP rate limited; try again shortly", nil)
	case errors.Is(err, sms.ErrPermanent):
		return apierr.ValidationFailed("unable to send OTP", nil)
	case errors.Is(err, sms.ErrTransient):
		return apierr.ValidationFailed("SMS service temporarily unavailable", nil)
	default:
		return err
	}
}
