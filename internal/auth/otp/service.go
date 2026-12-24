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

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/notify/template"
	"github.com/hacker14398/stampr-backend/internal/observability"
	"github.com/hacker14398/stampr-backend/internal/ratelimit"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/sms"
)

const (
	defaultTTL      = 10 * time.Minute
	defaultMaxTries = 5
	bcryptCost      = 10
	codeDigits      = 6

	// ResendCooldown is the minimum gap between two OTP sends to the same
	// phone for the same purpose (plan Phase 1: resend 429 inside 30 s).
	ResendCooldown = 30 * time.Second
	// MaxSendsPerHour caps OTP sends per phone and purpose (plan Phase 1: at
	// most 5 per phone per hour). Shared by signup, resend and password change.
	MaxSendsPerHour = 5

	// TestCode is the fixed code for phones on the OTP_TEST_PHONES allow-list
	// (development and staging only).
	TestCode = "123456"
)

// Service issues and verifies phone OTPs.
type Service struct {
	repo       repo.OTPRepo
	sms        sms.Provider
	ttl        time.Duration
	budget     ratelimit.Allower
	testPhones map[string]struct{}
}

// NewService returns an OTP service wired with storage and an SMS adapter.
// Sends are not throttled until a budget is set with WithSendBudget.
func NewService(otpRepo repo.OTPRepo, smsProvider sms.Provider) *Service {
	return &Service{
		repo:   otpRepo,
		sms:    smsProvider,
		ttl:    defaultTTL,
		budget: ratelimit.Unlimited{},
	}
}

// WithSendBudget sets the per-phone send budget consulted by Reserve
// (typically ratelimit.NewSendBudget(rdb, …, ResendCooldown, MaxSendsPerHour,
// time.Hour)). It returns s for chaining.
func (s *Service) WithSendBudget(b ratelimit.Allower) *Service {
	if b != nil {
		s.budget = b
	}
	return s
}

// WithTestPhones sets the OTP_TEST_PHONES allow-list: for these E.164 numbers
// the code is always TestCode and no SMS is sent (store-review and QA
// accounts). Config refuses the list in production. It returns s for chaining.
func (s *Service) WithTestPhones(phones []string) *Service {
	if len(phones) == 0 {
		return s
	}
	s.testPhones = make(map[string]struct{}, len(phones))
	for _, p := range phones {
		s.testPhones[p] = struct{}{}
	}
	return s
}

// isTestPhone reports whether phone is on the OTP_TEST_PHONES allow-list.
func (s *Service) isTestPhone(phone string) bool {
	_, ok := s.testPhones[phone]
	return ok
}

// Reserve takes one send from the phone's budget for purpose, or returns a 429
// rate_limited error with Retry-After. Callers reserve before any side effect,
// and for unauthenticated routes before looking the phone up, so the answer
// never depends on whether the phone is registered. A Redis failure fails
// closed (an SMS costs money and is the SMS-pumping target).
func (s *Service) Reserve(ctx context.Context, phone string, purpose domain.OTPPurpose) error {
	dec, err := s.budget.Allow(ctx, string(purpose)+":"+phone)
	if err != nil {
		return err
	}
	if dec.Locked {
		return apierr.RateLimited("too many codes requested for this phone; try again later", dec.RetryAfter)
	}
	return nil
}

// Issue invalidates any prior active OTP for the phone+purpose, stores a new
// hashed code, and sends it via the configured SMS provider. A phone on the
// OTP_TEST_PHONES allow-list gets TestCode and no SMS.
func (s *Service) Issue(ctx context.Context, phone string, purpose domain.OTPPurpose, accountID *uuid.UUID) error {
	testPhone := s.isTestPhone(phone)
	code := TestCode
	if !testPhone {
		var err error
		if code, err = generateCode(); err != nil {
			return fmt.Errorf("generate otp: %w", err)
		}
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

	if testPhone {
		observability.LoggerFrom(ctx).Warn("OTP_TEST_PHONES: fixed test code issued, no SMS sent",
			"phone_last4", last4(phone), "purpose", string(purpose))
		return nil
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

// ErrAccountMismatch is the error VerifyAndConsume returns when the code is
// right but belongs to a different account than the caller expected.
var ErrAccountMismatch = apierr.Conflict("this code was issued for a different signup attempt; please sign up again")

// Verify checks code against the active OTP for phone+purpose and consumes it
// on success.
func (s *Service) Verify(ctx context.Context, phone string, purpose domain.OTPPurpose, code string) error {
	_, err := s.VerifyAndConsume(ctx, phone, purpose, code, nil)
	return err
}

// VerifyAndConsume checks code against the active OTP for phone+purpose and
// consumes it on success, returning the consumed row.
//
// The attempt is counted atomically before the code is compared (M2), so
// parallel guesses cannot exceed the 5-attempt cap. When expectAccount is
// non-nil and the OTP belongs to another account, the code is not consumed and
// ErrAccountMismatch is returned.
func (s *Service) VerifyAndConsume(ctx context.Context, phone string, purpose domain.OTPPurpose, code string, expectAccount *uuid.UUID) (*domain.OTPCode, error) {
	row, err := s.repo.ClaimAttempt(ctx, phone, purpose)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return nil, apierr.NotFound("no active OTP for this phone")
		}
		return nil, err
	}

	if err := bcrypt.CompareHashAndPassword([]byte(row.CodeHash), []byte(code)); err != nil {
		if row.Attempts >= row.MaxAttempts {
			return nil, apierr.Conflict("too many incorrect OTP attempts")
		}
		return nil, apierr.ValidationFailed("invalid OTP code", nil)
	}

	if expectAccount != nil && (row.AccountID == nil || *row.AccountID != *expectAccount) {
		return nil, ErrAccountMismatch
	}

	if err := s.repo.Consume(ctx, row.ID, time.Now().UTC()); err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			// A parallel request with the same correct code consumed it first.
			return nil, apierr.NotFound("no active OTP for this phone")
		}
		return nil, err
	}
	return row, nil
}

// last4 is the loggable tail of a phone number.
func last4(phone string) string {
	if len(phone) <= 4 {
		return phone
	}
	return phone[len(phone)-4:]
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
