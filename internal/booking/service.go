// Package booking implements the authenticated account's booking lifecycle up
// to payment (spec §2.5, §5.6): create a draft booking whose per-applicant fees
// are locked from the catalogue pricing, then read/modify/cancel it. Fee
// computation is delegated to the catalogue quote engine so pricing rules live
// in one place; persistence of a booking plus its applications is atomic.
package booking

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/catalogue"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/state"
)

// minorAgeYears is the age below which an applicant is priced as a minor. The
// spec leaves the threshold implicit; we use the common under-18 rule.
const minorAgeYears = 18

// Pricer computes a locked quote. Satisfied by *catalogue.Service.
type Pricer interface {
	Quote(ctx context.Context, countryCode, code string, in catalogue.QuoteInput) (*catalogue.QuoteResult, error)
}

// Service runs the booking lifecycle.
type Service struct {
	bookings   repo.BookingRepo
	applicants repo.ApplicantRepo
	visaTypes  repo.VisaTypeRepo
	pricer     Pricer
}

// NewService returns a booking service.
func NewService(bookings repo.BookingRepo, applicants repo.ApplicantRepo, visaTypes repo.VisaTypeRepo, pricer Pricer) *Service {
	return &Service{bookings: bookings, applicants: applicants, visaTypes: visaTypes, pricer: pricer}
}

// CreateInput is the validated input to create a booking.
type CreateInput struct {
	DestinationCountryCode string
	VisaTypeID             uuid.UUID
	ProcessingSpeed        domain.ProcessingSpeed
	ValidityLabel          *string
	EntryType              *domain.EntryType
	ApplicantIDs           []uuid.UUID
}

// Result is a booking together with its applications.
type Result struct {
	Booking      *domain.Booking
	Applications []*domain.Application
}

// Create prices and persists a new draft booking with one application per
// applicant.
func (s *Service) Create(ctx context.Context, accountID uuid.UUID, in CreateInput) (*Result, error) {
	b, apps, err := s.price(ctx, accountID, in)
	if err != nil {
		return nil, err
	}
	if err := s.bookings.Create(ctx, b, apps); err != nil {
		return nil, mapConflict(err)
	}
	return &Result{Booking: b, Applications: apps}, nil
}

// Get returns one of the account's bookings with its applications.
func (s *Service) Get(ctx context.Context, accountID, id uuid.UUID) (*Result, error) {
	b, err := s.bookings.GetByID(ctx, accountID, id)
	if err != nil {
		return nil, mapNotFound(err)
	}
	apps, err := s.bookings.ListApplications(ctx, accountID, id)
	if err != nil {
		return nil, err
	}
	return &Result{Booking: b, Applications: apps}, nil
}

// List returns the account's bookings (without applications).
func (s *Service) List(ctx context.Context, accountID uuid.UUID) ([]*domain.Booking, error) {
	return s.bookings.ListByAccount(ctx, accountID)
}

// ListApplications returns the applications of one of the account's bookings.
func (s *Service) ListApplications(ctx context.Context, accountID, bookingID uuid.UUID) ([]*domain.Application, error) {
	if _, err := s.bookings.GetByID(ctx, accountID, bookingID); err != nil {
		return nil, mapNotFound(err)
	}
	return s.bookings.ListApplications(ctx, accountID, bookingID)
}

// GetApplication returns one of the account's applications.
func (s *Service) GetApplication(ctx context.Context, accountID, id uuid.UUID) (*domain.Application, error) {
	a, err := s.bookings.GetApplication(ctx, accountID, id)
	if err != nil {
		return nil, mapNotFound(err)
	}
	return a, nil
}

// StatusChange is one user-visible status change of an application.
type StatusChange struct {
	Status    domain.ApplicationUserFacingStatus
	ChangedAt time.Time
}

// StatusHistory returns the user-visible status timeline of one of the
// account's applications (spec §5.6). Internal states are mapped to their
// user-facing status and consecutive repeats collapsed, so internal-only moves
// (e.g. draft → payment_pending → draft) never surface.
func (s *Service) StatusHistory(ctx context.Context, accountID, id uuid.UUID) ([]StatusChange, error) {
	if _, err := s.GetApplication(ctx, accountID, id); err != nil {
		return nil, err
	}
	rows, err := s.bookings.ListStateHistory(ctx, accountID, id)
	if err != nil {
		return nil, err
	}
	return collapseHistory(rows), nil
}

func collapseHistory(rows []domain.ApplicationStateChange) []StatusChange {
	out := []StatusChange{}
	for _, r := range rows {
		st := state.UserFacing(r.ToState)
		if len(out) > 0 && out[len(out)-1].Status == st {
			continue
		}
		out = append(out, StatusChange{Status: st, ChangedAt: r.ChangedAt})
	}
	return out
}

// Preview returns the data for the filled-form preview of one of the
// account's applications.
func (s *Service) Preview(ctx context.Context, accountID, id uuid.UUID) (*domain.ApplicationPreview, error) {
	p, err := s.bookings.GetApplicationPreview(ctx, accountID, id)
	if err != nil {
		return nil, mapNotFound(err)
	}
	return p, nil
}

// UpdateInput is a partial patch to a draft booking. Any change re-prices the
// whole booking. A nil ApplicantIDs keeps the current applicant set.
type UpdateInput struct {
	ProcessingSpeed *domain.ProcessingSpeed
	ValidityLabel   *string
	SetValidity     bool
	EntryType       *domain.EntryType
	SetEntry        bool
	ApplicantIDs    []uuid.UUID
}

// UpdateDraft re-prices a draft booking and applies the patch. Applications
// are kept per applicant (same id, documents and history) with their fees
// updated in place; added applicants get a new application and dropped ones
// are removed (review H6). The write is refused if the booking left draft or
// changed after it was read here.
func (s *Service) UpdateDraft(ctx context.Context, accountID, id uuid.UUID, in UpdateInput) (*Result, error) {
	current, err := s.bookings.GetByID(ctx, accountID, id)
	if err != nil {
		return nil, mapNotFound(err)
	}
	if current.Status != domain.BookingStatusDraft {
		return nil, apierr.Conflict("booking is not editable")
	}

	// Start from the current booking and apply the patch.
	create := CreateInput{
		DestinationCountryCode: current.DestinationCountryCode,
		VisaTypeID:             current.VisaTypeID,
		ProcessingSpeed:        current.ProcessingSpeed,
		ValidityLabel:          current.ValidityLabel,
		EntryType:              current.EntryType,
	}
	if in.ProcessingSpeed != nil {
		create.ProcessingSpeed = *in.ProcessingSpeed
	}
	if in.SetValidity {
		create.ValidityLabel = in.ValidityLabel
	}
	if in.SetEntry {
		create.EntryType = in.EntryType
	}
	if in.ApplicantIDs != nil {
		create.ApplicantIDs = in.ApplicantIDs
	} else {
		apps, err := s.bookings.ListApplications(ctx, accountID, id)
		if err != nil {
			return nil, err
		}
		for _, a := range apps {
			create.ApplicantIDs = append(create.ApplicantIDs, a.ApplicantID)
		}
	}

	b, apps, err := s.price(ctx, accountID, create)
	if err != nil {
		return nil, err
	}
	b.ID = current.ID
	// The repo re-checks draft status and current.UpdatedAt under the booking
	// lock, so an edit racing order creation (or another edit) is refused
	// rather than applied to a booking in checkout (review C3).
	if err := s.bookings.UpdateDraft(ctx, b, apps, current.UpdatedAt); err != nil {
		switch {
		case errors.Is(err, repo.ErrInvalidState):
			return nil, apierr.Conflict("booking is not editable")
		case errors.Is(err, repo.ErrStale):
			return nil, apierr.Conflict("booking was changed by another request; reload it and retry")
		}
		return nil, mapConflict(err)
	}
	return &Result{Booking: b, Applications: apps}, nil
}

// Cancel cancels one of the account's bookings if its state allows it. The
// booking, its applications and any open payment order change together in one
// transaction (review H1, D13).
func (s *Service) Cancel(ctx context.Context, accountID, id uuid.UUID, reason string) (*domain.Booking, error) {
	b, err := s.bookings.Cancel(ctx, accountID, id, reason)
	if err != nil {
		if errors.Is(err, repo.ErrInvalidState) {
			// From the account's view, a disallowed cancel is a state conflict.
			return nil, apierr.Conflict("booking cannot be cancelled in its current state")
		}
		return nil, mapNotFound(err)
	}
	return b, nil
}

// price validates the visa type and applicants, computes the locked quote, and
// builds an unsaved booking + applications (no IDs assigned).
func (s *Service) price(ctx context.Context, accountID uuid.UUID, in CreateInput) (*domain.Booking, []*domain.Application, error) {
	if len(in.ApplicantIDs) == 0 {
		return nil, nil, apierr.ValidationFailed("at least one applicant is required",
			[]apierr.FieldDetail{{Field: "applicant_ids", Issue: "must contain at least one applicant"}})
	}
	if hasDuplicateID(in.ApplicantIDs) {
		return nil, nil, apierr.ValidationFailed("applicant_ids must be unique",
			[]apierr.FieldDetail{{Field: "applicant_ids", Issue: "duplicate applicant"}})
	}

	vt, err := s.visaTypes.GetByID(ctx, in.VisaTypeID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return nil, nil, apierr.ValidationFailed("unknown visa type",
				[]apierr.FieldDetail{{Field: "visa_type_id", Issue: "not found"}})
		}
		return nil, nil, err
	}
	if vt.CountryCode != in.DestinationCountryCode {
		return nil, nil, apierr.ValidationFailed("destination_country_code does not match the visa type",
			[]apierr.FieldDetail{{Field: "destination_country_code", Issue: "does not match visa_type_id"}})
	}

	// Resolve each applicant (ownership) and derive its age band.
	now := time.Now().UTC()
	quoteApplicants := make([]catalogue.QuoteApplicant, 0, len(in.ApplicantIDs))
	for _, aid := range in.ApplicantIDs {
		applicant, err := s.applicants.GetByID(ctx, accountID, aid)
		if err != nil {
			if errors.Is(err, repo.ErrNotFound) {
				return nil, nil, apierr.ValidationFailed("unknown applicant",
					[]apierr.FieldDetail{{Field: "applicant_ids", Issue: "applicant not found for this account"}})
			}
			return nil, nil, err
		}
		quoteApplicants = append(quoteApplicants, catalogue.QuoteApplicant{AgeBand: ageBand(applicant.DateOfBirth, now)})
	}

	quote, err := s.pricer.Quote(ctx, vt.CountryCode, vt.Code, catalogue.QuoteInput{
		ProcessingSpeed: in.ProcessingSpeed,
		ValidityLabel:   in.ValidityLabel,
		EntryType:       in.EntryType,
		Applicants:      quoteApplicants,
	})
	if err != nil {
		return nil, nil, err
	}

	b := &domain.Booking{
		AccountID:              accountID,
		DestinationCountryCode: vt.CountryCode,
		VisaTypeID:             vt.ID,
		ProcessingSpeed:        in.ProcessingSpeed,
		ValidityLabel:          in.ValidityLabel,
		EntryType:              in.EntryType,
		TotalAmountPaise:       quote.TotalPaise,
		Currency:               quote.Currency,
		Status:                 domain.BookingStatusDraft,
	}

	// Each application stores its net fees: the service fee less its share of
	// the group discount, so the fees sum exactly to the booking total and a
	// per-application refund never exceeds what was paid (review H7).
	apps := make([]*domain.Application, 0, len(in.ApplicantIDs))
	var sum int64
	for i, aid := range in.ApplicantIDs {
		li := quote.LineItems[i]
		sum += li.NetServiceFeePaise() + li.EmbassyFeePaise
		apps = append(apps, &domain.Application{
			ApplicantID:            aid,
			ServiceFeePaise:        li.NetServiceFeePaise(),
			EmbassyFeePaise:        li.EmbassyFeePaise,
			DestinationCountryCode: vt.CountryCode,
			VisaTypeID:             vt.ID,
			ProcessingSpeed:        in.ProcessingSpeed,
			InternalStatus:         domain.AppStatusDraft,
			UserFacingStatus:       state.UserFacing(domain.AppStatusDraft),
		})
	}
	if sum != b.TotalAmountPaise {
		return nil, nil, fmt.Errorf("booking pricing: application fees sum to %d, total is %d", sum, b.TotalAmountPaise)
	}
	return b, apps, nil
}

func ageBand(dob, at time.Time) domain.AgeBand {
	years := at.Year() - dob.Year()
	if at.Month() < dob.Month() || (at.Month() == dob.Month() && at.Day() < dob.Day()) {
		years--
	}
	if years < minorAgeYears {
		return domain.AgeBandMinor
	}
	return domain.AgeBandAdult
}

func hasDuplicateID(ids []uuid.UUID) bool {
	seen := make(map[uuid.UUID]struct{}, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			return true
		}
		seen[id] = struct{}{}
	}
	return false
}

func mapNotFound(err error) error {
	if errors.Is(err, repo.ErrNotFound) {
		return apierr.NotFound("booking not found")
	}
	return err
}

func mapConflict(err error) error {
	if errors.Is(err, repo.ErrActiveApplication) {
		return apierr.Conflict("an applicant already has an active application for this destination and visa type")
	}
	if errors.Is(err, repo.ErrConflict) {
		return apierr.Conflict("booking conflicts with its current state; reload it and retry")
	}
	return mapNotFound(err)
}
