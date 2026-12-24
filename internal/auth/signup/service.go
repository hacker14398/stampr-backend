// Package signup orchestrates account registration and phone verification (spec §5.2).
//
// Account lifecycle (spec 02/05): signup creates an active account with
// phone_verified_at = null; login is blocked until the phone OTP is verified.
// An unverified account holds no claim on its email or phone: a later signup
// for the same email or phone replaces it (H5). This is what stops anyone from
// locking a victim out by signing up with their email or phone and never
// verifying. Once the phone is verified the email and phone are taken and a
// new signup gets 409.
package signup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/async"
	"github.com/hacker14398/stampr-backend/internal/auth/otp"
	"github.com/hacker14398/stampr-backend/internal/auth/password"
	"github.com/hacker14398/stampr-backend/internal/consent"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

// ConsentInput is one consent choice from the signup form.
type ConsentInput struct {
	Type    domain.ConsentType
	Version string
	Granted bool
}

// Input is everything needed to register a new account.
type Input struct {
	AccountType   domain.AccountType
	Email         string
	Phone         string
	PlainPassword string
	// FullName is required for individual accounts and optional for business
	// ones (Phase 1 contract §1). It is trimmed before it is stored.
	FullName          *string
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
	// Replaced reports that one or more unverified accounts holding this email
	// or phone were replaced by this signup.
	Replaced bool
}

// ResendResult is the (always identical in shape) answer to an OTP resend.
type ResendResult struct {
	OTPSentAt         time.Time
	ResendAvailableAt time.Time
}

// Service handles signup business logic.
type Service struct {
	accounts repo.AccountRepo
	signups  repo.SignupRepo
	otp      *otp.Service
	dispatch async.Dispatcher
}

// NewService returns a signup service. signups is usually the same Postgres
// account repo as accounts (it implements both contracts).
func NewService(accounts repo.AccountRepo, signups repo.SignupRepo, otpSvc *otp.Service) *Service {
	return &Service{accounts: accounts, signups: signups, otp: otpSvc, dispatch: async.Inline{}}
}

// WithDispatcher sets where ResendOTP does its account lookup and send (a
// background runner in production, so the response time does not reveal
// whether the phone is registered). It returns s for chaining.
func (s *Service) WithDispatcher(d async.Dispatcher) *Service {
	if d != nil {
		s.dispatch = d
	}
	return s
}

// Signup creates the account and its consents in one transaction, then sends
// the phone OTP after the commit (H5).
//
// An existing phone-verified account with this email or phone is a 409. An
// existing unverified one is replaced: deleted with its consents and OTPs in
// the same transaction as the new account is created. So a retry after a
// failed SMS simply re-issues a code, and an unverified account created by
// someone else cannot block the real owner. The handler binds the new account
// to the caller's browser (see VerifyPhoneOTP) so a code triggered by somebody
// else's signup cannot verify this one.
func (s *Service) Signup(ctx context.Context, in Input) (*Result, error) {
	if err := password.Validate(in.PlainPassword); err != nil {
		return nil, apierr.ValidationFailed(err.Error(), []apierr.FieldDetail{{Field: "password", Issue: err.Error()}})
	}
	if err := validateBusinessFields(in); err != nil {
		return nil, err
	}
	fullName, err := normalizeSignupFullName(in.AccountType, in.FullName)
	if err != nil {
		return nil, err
	}

	grants, versions, err := parseConsents(in.Consents)
	if err != nil {
		return nil, err
	}
	if err := consent.ValidateGrant(grants, versions); err != nil {
		return nil, apierr.ValidationFailed(err.Error(), nil)
	}

	replace, err := s.replaceableAccounts(ctx, in.Email, in.Phone)
	if err != nil {
		return nil, err
	}

	// Take the SMS from the phone's budget before writing anything, so a
	// throttled signup leaves no account behind without a code.
	if err := s.otp.Reserve(ctx, in.Phone, domain.OTPPurposeSignup); err != nil {
		return nil, err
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
		FullName:          fullName,
		BusinessLegalName: in.BusinessLegalName,
		BusinessGSTIN:     in.BusinessGSTIN,
		BusinessPAN:       in.BusinessPAN,
	}

	var ipPtr, uaPtr *string
	if in.IPAddress != "" {
		ipPtr = &in.IPAddress
	}
	if in.UserAgent != "" {
		uaPtr = &in.UserAgent
	}
	var rows []domain.Consent
	for _, c := range in.Consents { // duplicates were rejected by parseConsents
		if !c.Granted {
			continue
		}
		text, _ := consent.Text(c.Type, c.Version)
		rows = append(rows, domain.Consent{
			ConsentType:    c.Type,
			ConsentVersion: c.Version,
			TextSnapshot:   text,
			IPAddress:      ipPtr,
			UserAgent:      uaPtr,
		})
	}

	if err := s.signups.CreateAccountWithConsents(ctx, account, rows, replace); err != nil {
		if errors.Is(err, repo.ErrConflict) {
			return nil, apierr.Conflict("email or phone already in use")
		}
		return nil, err
	}

	// The SMS goes out only after the account is committed. If it fails the
	// account stays unverified, and a retry of signup or POST /auth/otp/resend
	// re-issues the code.
	sentAt := time.Now().UTC()
	accountID := account.ID
	if err := s.otp.Issue(ctx, in.Phone, domain.OTPPurposeSignup, &accountID); err != nil {
		return nil, err
	}

	return &Result{
		AccountID:      account.ID,
		PhoneOTPSentAt: sentAt,
		Replaced:       len(replace) > 0,
	}, nil
}

// replaceableAccounts returns the unverified accounts holding email or phone,
// or a 409 if either is held by a verified (or non-active) account.
func (s *Service) replaceableAccounts(ctx context.Context, email, phone string) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	lookups := []func(context.Context, string) (*domain.Account, error){s.accounts.GetByEmail, s.accounts.GetByPhone}
	keys := []string{email, phone}
	for i, get := range lookups {
		a, err := get(ctx, keys[i])
		if errors.Is(err, repo.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if a.PhoneVerifiedAt != nil || a.Status != domain.AccountStatusActive {
			return nil, apierr.Conflict("email or phone already in use")
		}
		if len(ids) == 0 || ids[0] != a.ID {
			ids = append(ids, a.ID)
		}
	}
	return ids, nil
}

// VerifyPhoneOTP verifies the signup OTP and marks the phone as verified.
//
// expectAccount, when known, is the account the caller's own signup created
// (the handler reads it from the signup-binding cookie). A code that belongs
// to a different account, because someone else signed up with this phone in
// between, is refused instead of logging the caller into that account.
func (s *Service) VerifyPhoneOTP(ctx context.Context, phone, code string, expectAccount *uuid.UUID) (*domain.Account, error) {
	row, err := s.otp.VerifyAndConsume(ctx, phone, domain.OTPPurposeSignup, code, expectAccount)
	if err != nil {
		return nil, err
	}

	var accountID uuid.UUID
	if row.AccountID != nil {
		accountID = *row.AccountID
	} else {
		// OTP rows written before account binding existed carry no account id.
		a, err := s.accounts.GetByPhone(ctx, phone)
		if err != nil {
			if errors.Is(err, repo.ErrNotFound) {
				return nil, apierr.NotFound("account not found for this phone")
			}
			return nil, err
		}
		accountID = a.ID
	}

	account, err := s.accounts.MarkPhoneVerified(ctx, accountID, time.Now().UTC())
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return nil, apierr.NotFound("account not found for this phone")
		}
		return nil, err
	}
	return account, nil
}

// ResendOTP re-sends the signup code for phone (POST /auth/otp/resend).
//
// The answer is the same whether or not the phone belongs to an unverified
// account (no enumeration): the send budget (one per 30 s, five per hour per
// phone) is charged first, keyed by the phone alone, and the lookup and send
// happen on the dispatcher after the response. Only an active, unverified
// account gets a new code; anything else is silently ignored.
func (s *Service) ResendOTP(ctx context.Context, phone string, purpose domain.OTPPurpose) (*ResendResult, error) {
	if purpose != domain.OTPPurposeSignup {
		return nil, apierr.ValidationFailed("unsupported purpose",
			[]apierr.FieldDetail{{Field: "purpose", Issue: "must be signup"}})
	}
	if err := s.otp.Reserve(ctx, phone, purpose); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	s.dispatch.Go(ctx, "otp.resend", func(ctx context.Context) error {
		a, err := s.accounts.GetByPhone(ctx, phone)
		if errors.Is(err, repo.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if a.PhoneVerifiedAt != nil || a.Status != domain.AccountStatusActive {
			return nil
		}
		id := a.ID
		return s.otp.Issue(ctx, phone, purpose, &id)
	})

	return &ResendResult{OTPSentAt: now, ResendAvailableAt: now.Add(otp.ResendCooldown)}, nil
}

// normalizeSignupFullName applies the signup rule for full_name: required for
// individual accounts; optional for business accounts, where a blank value is
// treated as not given.
func normalizeSignupFullName(t domain.AccountType, in *string) (*string, error) {
	if in == nil || strings.TrimSpace(*in) == "" {
		if t == domain.AccountTypeIndividual {
			return nil, apierr.ValidationFailed("full_name is required for individual accounts",
				[]apierr.FieldDetail{{Field: "full_name", Issue: "is required"}})
		}
		return nil, nil
	}
	name, err := domain.NormalizeFullName(*in)
	if err != nil {
		return nil, apierr.ValidationFailed("full_name "+err.Error(),
			[]apierr.FieldDetail{{Field: "full_name", Issue: err.Error()}})
	}
	return &name, nil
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
