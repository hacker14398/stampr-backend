// Package signup orchestrates account registration and phone verification (spec §5.2).
package signup

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/itachi47/stampr-backend/internal/auth/otp"
	"github.com/itachi47/stampr-backend/internal/auth/password"
	"github.com/itachi47/stampr-backend/internal/consent"
	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/http/apierr"
	"github.com/itachi47/stampr-backend/internal/repo"
)

// ConsentInput is one consent choice from the signup form.
type ConsentInput struct {
	Type    domain.ConsentType
	Version string
	Granted bool
}

// Input is everything needed to register a new account.
type Input struct {
	AccountType       domain.AccountType
	Email             string
	Phone             string
	PlainPassword     string
	BusinessLegalName *string
	BusinessGSTIN     *string
	BusinessPAN       *string
	Consents          []ConsentInput
	IPAddress         string
	UserAgent         string
}

// Result is returned after a successful signup.
type Result struct {
	AccountID      uuid.UUID
	PhoneOTPSentAt time.Time
}

// Service handles signup business logic.
type Service struct {
	accounts repo.AccountRepo
	consents repo.ConsentRepo
	otp      *otp.Service
}

// NewService returns a signup service.
func NewService(accounts repo.AccountRepo, consents repo.ConsentRepo, otpSvc *otp.Service) *Service {
	return &Service{accounts: accounts, consents: consents, otp: otpSvc}
}

// Signup creates the account, records granted consents, and sends a phone OTP.
func (s *Service) Signup(ctx context.Context, in Input) (*Result, error) {
	if err := password.Validate(in.PlainPassword); err != nil {
		return nil, apierr.ValidationFailed(err.Error(), []apierr.FieldDetail{{Field: "password", Issue: err.Error()}})
	}
	if err := validateBusinessFields(in); err != nil {
		return nil, err
	}

	grants, versions, err := parseConsents(in.Consents)
	if err != nil {
		return nil, err
	}
	if err := consent.ValidateGrant(grants, versions); err != nil {
		return nil, apierr.ValidationFailed(err.Error(), nil)
	}

	hash, err := password.Hash(in.PlainPassword)
	if err != nil {
		return nil, fmt.Errorf("hash password: %w", err)
	}

	account := &domain.Account{
		AccountType:       in.AccountType,
		Email:             in.Email,
		Phone:             in.Phone,
		PasswordHash:      hash,
		Status:            domain.AccountStatusActive,
		BusinessLegalName: in.BusinessLegalName,
		BusinessGSTIN:     in.BusinessGSTIN,
		BusinessPAN:       in.BusinessPAN,
	}

	if err := s.accounts.Create(ctx, account); err != nil {
		if errors.Is(err, repo.ErrConflict) {
			return nil, apierr.Conflict("email or phone already in use")
		}
		return nil, err
	}

	var ipPtr, uaPtr *string
	if in.IPAddress != "" {
		ipPtr = &in.IPAddress
	}
	if in.UserAgent != "" {
		uaPtr = &in.UserAgent
	}

	for t, granted := range grants {
		if !granted {
			continue
		}
		text, _ := consent.Text(t, versions[t])
		row := &domain.Consent{
			AccountID:      account.ID,
			ConsentType:    t,
			ConsentVersion: versions[t],
			TextSnapshot:   text,
			IPAddress:      ipPtr,
			UserAgent:      uaPtr,
		}
		if err := s.consents.Create(ctx, row); err != nil {
			return nil, err
		}
	}

	sentAt := time.Now().UTC()
	accountID := account.ID
	if err := s.otp.Issue(ctx, in.Phone, domain.OTPPurposeSignup, &accountID); err != nil {
		return nil, err
	}

	return &Result{
		AccountID:      account.ID,
		PhoneOTPSentAt: sentAt,
	}, nil
}

// VerifyPhoneOTP verifies the signup OTP and marks the account phone as verified.
func (s *Service) VerifyPhoneOTP(ctx context.Context, phone, code string) (*domain.Account, error) {
	if err := s.otp.Verify(ctx, phone, domain.OTPPurposeSignup, code); err != nil {
		return nil, err
	}

	account, err := s.accounts.GetByPhone(ctx, phone)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return nil, apierr.NotFound("account not found for this phone")
		}
		return nil, err
	}
	if account.PhoneVerifiedAt != nil {
		return account, nil
	}

	now := time.Now().UTC()
	account.PhoneVerifiedAt = &now
	if err := s.accounts.Update(ctx, account); err != nil {
		return nil, err
	}
	return account, nil
}

func validateBusinessFields(in Input) error {
	if in.AccountType == domain.AccountTypeBusiness {
		if in.BusinessLegalName == nil || *in.BusinessLegalName == "" {
			return apierr.ValidationFailed("business_legal_name is required for business accounts", []apierr.FieldDetail{{Field: "business_legal_name", Issue: "is required"}})
		}
		if in.BusinessGSTIN == nil || *in.BusinessGSTIN == "" {
			return apierr.ValidationFailed("business_gstin is required for business accounts", []apierr.FieldDetail{{Field: "business_gstin", Issue: "is required"}})
		}
		if in.BusinessPAN == nil || *in.BusinessPAN == "" {
			return apierr.ValidationFailed("business_pan is required for business accounts", []apierr.FieldDetail{{Field: "business_pan", Issue: "is required"}})
		}
	}
	return nil
}

func parseConsents(items []ConsentInput) (grants map[domain.ConsentType]bool, versions map[domain.ConsentType]string, err error) {
	grants = make(map[domain.ConsentType]bool)
	versions = make(map[domain.ConsentType]string)
	for _, c := range items {
		if _, seen := versions[c.Type]; seen {
			return nil, nil, apierr.ValidationFailed("duplicate consent type", []apierr.FieldDetail{{Field: "consents", Issue: fmt.Sprintf("duplicate type %s", c.Type)}})
		}
		grants[c.Type] = c.Granted
		versions[c.Type] = c.Version
	}
	return grants, versions, nil
}
