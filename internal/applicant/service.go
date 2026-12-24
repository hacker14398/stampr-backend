// Package applicant implements the authenticated CRUD for the people an account
// files visas for (spec §5.3, /me/applicants). The passport number is encrypted
// at the storage layer; this service deals only in plaintext at its boundary and
// enforces per-account ownership and passport uniqueness.
package applicant

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

// Service runs applicant CRUD.
type Service struct {
	applicants repo.ApplicantRepo
}

// NewService returns an applicant service.
func NewService(applicants repo.ApplicantRepo) *Service {
	return &Service{applicants: applicants}
}

// CreateInput is the full set of fields accepted when creating an applicant.
// Pre-parsed/validated by the handler.
type CreateInput struct {
	FirstName              string
	MiddleName             *string
	LastName               string
	DateOfBirth            time.Time
	Gender                 domain.Gender
	Nationality            string
	PassportNumber         *string
	PassportExpiryDate     *time.Time
	PassportIssuingCountry *string
	Phone                  *string
	Email                  *string
	Address                map[string]any
}

// UpdateInput is a partial patch: only non-nil fields are applied. SetAddress
// distinguishes an omitted address from one explicitly set.
type UpdateInput struct {
	FirstName              *string
	MiddleName             *string
	LastName               *string
	DateOfBirth            *time.Time
	Gender                 *domain.Gender
	Nationality            *string
	PassportNumber         *string
	PassportExpiryDate     *time.Time
	PassportIssuingCountry *string
	Phone                  *string
	Email                  *string
	Address                map[string]any
	SetAddress             bool
}

// Create inserts a new applicant for the account.
func (s *Service) Create(ctx context.Context, accountID uuid.UUID, in CreateInput) (*domain.Applicant, error) {
	if err := validateDOB(in.DateOfBirth); err != nil {
		return nil, err
	}

	a := &domain.Applicant{
		AccountID:              accountID,
		FirstName:              in.FirstName,
		MiddleName:             in.MiddleName,
		LastName:               in.LastName,
		DateOfBirth:            in.DateOfBirth,
		Gender:                 in.Gender,
		Nationality:            in.Nationality,
		PassportNumber:         in.PassportNumber,
		PassportExpiryDate:     in.PassportExpiryDate,
		PassportIssuingCountry: in.PassportIssuingCountry,
		Phone:                  in.Phone,
		Email:                  in.Email,
		Address:                in.Address,
	}
	if err := s.applicants.Create(ctx, a); err != nil {
		return nil, mapConflict(err)
	}
	return a, nil
}

// Get returns one of the account's applicants.
func (s *Service) Get(ctx context.Context, accountID, id uuid.UUID) (*domain.Applicant, error) {
	a, err := s.applicants.GetByID(ctx, accountID, id)
	if err != nil {
		return nil, mapNotFound(err)
	}
	return a, nil
}

// List returns the account's applicants.
func (s *Service) List(ctx context.Context, accountID uuid.UUID) ([]*domain.Applicant, error) {
	return s.applicants.ListByAccount(ctx, accountID)
}

// Update applies a partial patch to one of the account's applicants.
func (s *Service) Update(ctx context.Context, accountID, id uuid.UUID, in UpdateInput) (*domain.Applicant, error) {
	a, err := s.applicants.GetByID(ctx, accountID, id)
	if err != nil {
		return nil, mapNotFound(err)
	}

	if in.FirstName != nil {
		a.FirstName = *in.FirstName
	}
	if in.MiddleName != nil {
		a.MiddleName = in.MiddleName
	}
	if in.LastName != nil {
		a.LastName = *in.LastName
	}
	if in.DateOfBirth != nil {
		if err := validateDOB(*in.DateOfBirth); err != nil {
			return nil, err
		}
		a.DateOfBirth = *in.DateOfBirth
	}
	if in.Gender != nil {
		a.Gender = *in.Gender
	}
	if in.Nationality != nil {
		a.Nationality = *in.Nationality
	}
	if in.PassportNumber != nil {
		a.PassportNumber = in.PassportNumber
	}
	if in.PassportExpiryDate != nil {
		a.PassportExpiryDate = in.PassportExpiryDate
	}
	if in.PassportIssuingCountry != nil {
		a.PassportIssuingCountry = in.PassportIssuingCountry
	}
	if in.Phone != nil {
		a.Phone = in.Phone
	}
	if in.Email != nil {
		a.Email = in.Email
	}
	if in.SetAddress {
		a.Address = in.Address
	}

	if err := s.applicants.Update(ctx, a); err != nil {
		return nil, mapConflict(err)
	}
	return a, nil
}

// Delete soft-deletes one of the account's applicants.
func (s *Service) Delete(ctx context.Context, accountID, id uuid.UUID) error {
	if err := s.applicants.SoftDelete(ctx, accountID, id, time.Now().UTC()); err != nil {
		return mapNotFound(err)
	}
	return nil
}

func validateDOB(dob time.Time) error {
	if !dob.Before(time.Now().UTC()) {
		return apierr.ValidationFailed("date_of_birth must be in the past",
			[]apierr.FieldDetail{{Field: "date_of_birth", Issue: "must be in the past"}})
	}
	return nil
}

func mapNotFound(err error) error {
	if errors.Is(err, repo.ErrNotFound) {
		return apierr.NotFound("applicant not found")
	}
	return err
}

func mapConflict(err error) error {
	if errors.Is(err, repo.ErrConflict) {
		return apierr.Conflict("an applicant with this passport number already exists")
	}
	return mapNotFound(err)
}
