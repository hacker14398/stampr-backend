package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/state"
)

// BookingRepo is a Postgres-backed repo.BookingRepo. Booking creation is the
// first multi-row transaction in the repo layer: the booking and its
// applications are written atomically via pgx.Tx.
type BookingRepo struct {
	pool *pgxpool.Pool
}

var _ repo.BookingRepo = (*BookingRepo)(nil)

// NewBookingRepo returns a Postgres-backed booking repository.
func NewBookingRepo(pool *pgxpool.Pool) *BookingRepo {
	return &BookingRepo{pool: pool}
}

const bookingColumns = `
	id::text, account_id::text, destination_country_code, visa_type_id::text,
	processing_speed, validity_label, entry_type, total_amount_paise, currency,
	status, cancelled_at, cancellation_reason, created_at, updated_at`

const applicationColumns = `
	id::text, booking_id::text, applicant_id::text, service_fee_paise, embassy_fee_paise,
	destination_country_code, visa_type_id::text, processing_speed,
	internal_status, user_facing_status, assigned_worker_id::text,
	submitted_to_embassy_at, decision_received_at, decision_outcome, decision_notes,
	visa_number, visa_validity_from, visa_validity_to, created_at, updated_at`

func (r *BookingRepo) Create(ctx context.Context, b *domain.Booking, apps []*domain.Application) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	ids := make([]string, len(apps))
	for i, a := range apps {
		ids[i] = a.ApplicantID.String()
	}
	if err := refuseActiveApplicants(ctx, tx, ids, b.DestinationCountryCode, b.VisaTypeID.String(), ""); err != nil {
		return err
	}

	if err := insertBooking(ctx, tx, b); err != nil {
		return mapWriteErr(err)
	}
	for _, a := range apps {
		a.BookingID = b.ID
		if err := insertApplication(ctx, tx, a, b.AccountID); err != nil {
			return mapAppWriteErr(err)
		}
	}
	return tx.Commit(ctx)
}

func (r *BookingRepo) UpdateDraft(ctx context.Context, b *domain.Booking, apps []*domain.Application, expectedUpdatedAt time.Time) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	// Lock the booking: order creation locks it too, so an edit and a payment
	// start serialize, and an edit can never land after checkout began (C3).
	cur, err := lockBooking(ctx, tx, b.ID.String(), &b.AccountID)
	if err != nil {
		return err
	}
	if cur.Status != domain.BookingStatusDraft {
		return fmt.Errorf("%w: booking is %s", repo.ErrInvalidState, cur.Status)
	}
	if !cur.UpdatedAt.Equal(expectedUpdatedAt) {
		return fmt.Errorf("%w: booking %s was modified concurrently", repo.ErrStale, b.ID)
	}

	current, err := lockBookingApps(ctx, tx, b.ID.String())
	if err != nil {
		return err
	}
	byApplicant := make(map[string]lockedApp, len(current))
	for _, a := range current {
		byApplicant[a.applicantID] = a
	}
	wanted := make(map[string]bool, len(apps))
	var added []string
	for _, a := range apps {
		id := a.ApplicantID.String()
		wanted[id] = true
		if _, ok := byApplicant[id]; !ok {
			added = append(added, id)
		}
	}
	if err := refuseActiveApplicants(ctx, tx, added, cur.DestinationCountryCode, cur.VisaTypeID.String(), b.ID.String()); err != nil {
		return err
	}

	// Dropped applicants: delete their applications. Only a draft application
	// of a draft booking may be removed (its documents and history go with it).
	for _, a := range current {
		if wanted[a.applicantID] {
			continue
		}
		if a.status != domain.AppStatusDraft {
			return fmt.Errorf("%w: application %s is %s", repo.ErrInvalidState, a.id, a.status)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM applications WHERE id = $1::uuid`, a.id); err != nil {
			return err
		}
	}

	updated, err := scanBooking(tx.QueryRow(ctx, `
		UPDATE bookings SET
			processing_speed = $2::processing_speed, validity_label = $3, entry_type = $4::entry_type,
			total_amount_paise = $5
		WHERE id = $1::uuid
		RETURNING `+bookingColumns,
		b.ID.String(), string(b.ProcessingSpeed), b.ValidityLabel, entryArg(b.EntryType), b.TotalAmountPaise,
	))
	if err != nil {
		return mapWriteErr(err)
	}
	*b = *updated

	// Kept applicants keep their application (id, documents, history); only
	// the re-priced fees and the denormalized speed change. New applicants get
	// a new draft application.
	for _, a := range apps {
		a.BookingID = b.ID
		existing, ok := byApplicant[a.ApplicantID.String()]
		if !ok {
			if err := insertApplication(ctx, tx, a, b.AccountID); err != nil {
				return mapAppWriteErr(err)
			}
			continue
		}
		if existing.status != domain.AppStatusDraft {
			return fmt.Errorf("%w: application %s is %s", repo.ErrInvalidState, existing.id, existing.status)
		}
		var idStr, internal, userFacing string
		if err := tx.QueryRow(ctx, `
			UPDATE applications SET
				service_fee_paise = $2, embassy_fee_paise = $3, processing_speed = $4::processing_speed
			WHERE id = $1::uuid
			RETURNING id::text, internal_status, user_facing_status, created_at, updated_at`,
			existing.id, a.ServiceFeePaise, a.EmbassyFeePaise, string(a.ProcessingSpeed),
		).Scan(&idStr, &internal, &userFacing, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return mapWriteErr(err)
		}
		if a.ID, err = uuid.Parse(idStr); err != nil {
			return fmt.Errorf("parse application id: %w", err)
		}
		a.InternalStatus = domain.ApplicationInternalStatus(internal)
		a.UserFacingStatus = domain.ApplicationUserFacingStatus(userFacing)
	}
	return tx.Commit(ctx)
}

func (r *BookingRepo) Cancel(ctx context.Context, accountID, id uuid.UUID, reason string) (*domain.Booking, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	b, err := lockBooking(ctx, tx, id.String(), &accountID)
	if err != nil {
		return nil, err
	}
	if err := state.Booking.Can(string(b.Status), string(domain.BookingStatusCancelled), state.ActorAccount, reason); err != nil {
		return nil, fmt.Errorf("%w: %w", repo.ErrInvalidState, err)
	}
	b, err = scanBooking(tx.QueryRow(ctx, `
		UPDATE bookings SET
			status = 'cancelled'::booking_status, cancelled_at = now(), cancellation_reason = $3
		WHERE id = $1::uuid AND status = $2::booking_status
		RETURNING `+bookingColumns,
		b.ID.String(), string(b.Status), nullIfEmpty(reason),
	))
	if err != nil {
		return nil, err // the row is locked, so a status change here is impossible
	}

	// Cancel every application with the booking (D13), each validated by the
	// application machine; an already-cancelled one is left as is.
	apps, err := lockBookingApps(ctx, tx, b.ID.String())
	if err != nil {
		return nil, err
	}
	by := accountActor(accountID)
	for i := range apps {
		if apps[i].status == domain.AppStatusCancelled {
			continue
		}
		if err := transitionApp(ctx, tx, &apps[i], domain.AppStatusCancelled, by, reason); err != nil {
			return nil, err
		}
	}

	// Void the open order so a late capture on it is flagged for refund
	// instead of paying a cancelled booking (H1).
	if err := voidOpenPayments(ctx, tx, b.ID.String(), uuid.Nil, "voided: booking cancelled"); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return b, nil
}

// refuseActiveApplicants returns ErrActiveApplication if any of applicantIDs
// already has a post-payment active application for the destination + visa
// type (spec 05 POST /bookings 409). Drafts and in-checkout applications on
// other bookings do not block a new draft (D13); the clash with an
// in-checkout one surfaces when this booking starts payment.
func refuseActiveApplicants(ctx context.Context, tx pgx.Tx, applicantIDs []string, country, visaTypeID, excludeBookingID string) error {
	busy, err := applicantsBusy(ctx, tx, applicantIDs, country, visaTypeID, state.ActiveStatuses, excludeBookingID)
	if err != nil {
		return err
	}
	if busy {
		return repo.ErrActiveApplication
	}
	return nil
}

func (r *BookingRepo) GetByID(ctx context.Context, accountID, id uuid.UUID) (*domain.Booking, error) {
	q := `SELECT ` + bookingColumns + ` FROM bookings WHERE id = $1::uuid AND account_id = $2::uuid`
	return scanBooking(r.pool.QueryRow(ctx, q, id.String(), accountID.String()))
}

func (r *BookingRepo) ListByAccount(ctx context.Context, accountID uuid.UUID) ([]*domain.Booking, error) {
	q := `SELECT ` + bookingColumns + ` FROM bookings WHERE account_id = $1::uuid ORDER BY created_at DESC`
	rows, err := r.pool.Query(ctx, q, accountID.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*domain.Booking
	for rows.Next() {
		b, err := scanBooking(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *BookingRepo) ListApplications(ctx context.Context, accountID, bookingID uuid.UUID) ([]*domain.Application, error) {
	q := `SELECT ` + applicationColumns + `
		FROM applications a
		WHERE a.booking_id = $1::uuid
		  AND EXISTS (SELECT 1 FROM bookings b WHERE b.id = a.booking_id AND b.account_id = $2::uuid)
		ORDER BY a.created_at`
	rows, err := r.pool.Query(ctx, q, bookingID.String(), accountID.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*domain.Application
	for rows.Next() {
		a, err := scanApplication(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *BookingRepo) GetApplication(ctx context.Context, accountID, id uuid.UUID) (*domain.Application, error) {
	q := `SELECT ` + applicationColumns + `
		FROM applications a
		WHERE a.id = $1::uuid
		  AND EXISTS (SELECT 1 FROM bookings b WHERE b.id = a.booking_id AND b.account_id = $2::uuid)`
	return scanApplication(r.pool.QueryRow(ctx, q, id.String(), accountID.String()))
}

func (r *BookingRepo) ListStateHistory(ctx context.Context, accountID, id uuid.UUID) ([]domain.ApplicationStateChange, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT h.to_state, h.changed_at
		FROM application_state_history h
		JOIN applications a ON a.id = h.application_id
		JOIN bookings b ON b.id = a.booking_id
		WHERE h.application_id = $1::uuid AND b.account_id = $2::uuid
		ORDER BY h.changed_at`,
		id.String(), accountID.String(),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.ApplicationStateChange
	for rows.Next() {
		var (
			c  domain.ApplicationStateChange
			to string
		)
		if err := rows.Scan(&to, &c.ChangedAt); err != nil {
			return nil, err
		}
		c.ToState = domain.ApplicationInternalStatus(to)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *BookingRepo) GetApplicationPreview(ctx context.Context, accountID, id uuid.UUID) (*domain.ApplicationPreview, error) {
	var (
		p     domain.ApplicationPreview
		idStr string
	)
	err := r.pool.QueryRow(ctx, `
		SELECT a.id::text, a.user_facing_status, d.display_name, vt.display_name, a.processing_speed,
			b.validity_label, b.entry_type, a.service_fee_paise, a.embassy_fee_paise,
			ap.first_name, ap.middle_name, ap.last_name, ap.date_of_birth, ap.gender, ap.nationality,
			ap.passport_number_last4, ap.passport_expiry_date, ap.passport_issuing_country,
			ap.email::text, ap.phone
		FROM applications a
		JOIN bookings b ON b.id = a.booking_id
		JOIN applicants ap ON ap.id = a.applicant_id
		JOIN destinations d ON d.country_code = a.destination_country_code
		JOIN visa_types vt ON vt.id = a.visa_type_id
		WHERE a.id = $1::uuid AND b.account_id = $2::uuid`,
		id.String(), accountID.String(),
	).Scan(
		&idStr, &p.UserFacingStatus, &p.DestinationName, &p.VisaTypeName, &p.ProcessingSpeed,
		&p.ValidityLabel, &p.EntryType, &p.ServiceFeePaise, &p.EmbassyFeePaise,
		&p.FirstName, &p.MiddleName, &p.LastName, &p.DateOfBirth, &p.Gender, &p.Nationality,
		&p.PassportNumberLast4, &p.PassportExpiryDate, &p.PassportIssuingCountry,
		&p.Email, &p.Phone,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}
	if p.ApplicationID, err = uuid.Parse(idStr); err != nil {
		return nil, fmt.Errorf("parse application id: %w", err)
	}
	return &p, nil
}

// --- insert helpers (operate on any pgx querier: pool or tx) ---

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func insertBooking(ctx context.Context, q querier, b *domain.Booking) error {
	const sql = `
		INSERT INTO bookings (
			account_id, destination_country_code, visa_type_id, processing_speed,
			validity_label, entry_type, total_amount_paise, currency, status
		) VALUES (
			$1::uuid, $2, $3::uuid, $4::processing_speed, $5, $6::entry_type, $7, $8, $9::booking_status
		)
		RETURNING id::text, created_at, updated_at`
	var idStr string
	if err := q.QueryRow(ctx, sql,
		b.AccountID.String(), b.DestinationCountryCode, b.VisaTypeID.String(), string(b.ProcessingSpeed),
		b.ValidityLabel, entryArg(b.EntryType), b.TotalAmountPaise, b.Currency, string(b.Status),
	).Scan(&idStr, &b.CreatedAt, &b.UpdatedAt); err != nil {
		return err
	}
	id, err := uuid.Parse(idStr)
	if err != nil {
		return fmt.Errorf("parse booking id: %w", err)
	}
	b.ID = id
	return nil
}

// insertApplication inserts a and logs its initial state to
// application_state_history, attributed to the creating account. Every
// application starts in draft (spec §4.1); later states are reached only
// through validated transitions.
func insertApplication(ctx context.Context, q querier, a *domain.Application, accountID uuid.UUID) error {
	if a.InternalStatus != domain.AppStatusDraft || a.UserFacingStatus != state.UserFacing(domain.AppStatusDraft) {
		return fmt.Errorf("%w: a new application must start in draft, not %s", repo.ErrInvalidState, a.InternalStatus)
	}
	const sql = `
		INSERT INTO applications (
			booking_id, applicant_id, service_fee_paise, embassy_fee_paise,
			destination_country_code, visa_type_id, processing_speed,
			internal_status, user_facing_status
		) VALUES (
			$1::uuid, $2::uuid, $3, $4, $5, $6::uuid, $7::processing_speed,
			$8::application_internal_status, $9::application_user_facing_status
		)
		RETURNING id::text, created_at, updated_at`
	var idStr string
	if err := q.QueryRow(ctx, sql,
		a.BookingID.String(), a.ApplicantID.String(), a.ServiceFeePaise, a.EmbassyFeePaise,
		a.DestinationCountryCode, a.VisaTypeID.String(), string(a.ProcessingSpeed),
		string(a.InternalStatus), string(a.UserFacingStatus),
	).Scan(&idStr, &a.CreatedAt, &a.UpdatedAt); err != nil {
		return err
	}
	id, err := uuid.Parse(idStr)
	if err != nil {
		return fmt.Errorf("parse application id: %w", err)
	}
	a.ID = id
	_, err = q.Exec(ctx, `
		INSERT INTO application_state_history (application_id, to_state, changed_by_account_id)
		VALUES ($1::uuid, $2::application_internal_status, $3::uuid)`,
		a.ID.String(), string(a.InternalStatus), accountID.String(),
	)
	return err
}

// entryArg renders a nullable entry_type for a query parameter.
func entryArg(e *domain.EntryType) any {
	if e == nil {
		return nil
	}
	return string(*e)
}

func scanBooking(row pgx.Row) (*domain.Booking, error) {
	var br bookingRow
	if err := row.Scan(br.targets()...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}
	return br.booking()
}

// bookingRow is the scan target for bookingColumns.
type bookingRow struct {
	b                                    domain.Booking
	id, account, visaType, speed, status string
	entry                                *string
}

func (r *bookingRow) targets() []any {
	return []any{
		&r.id, &r.account, &r.b.DestinationCountryCode, &r.visaType, &r.speed, &r.b.ValidityLabel, &r.entry,
		&r.b.TotalAmountPaise, &r.b.Currency, &r.status, &r.b.CancelledAt, &r.b.CancellationReason,
		&r.b.CreatedAt, &r.b.UpdatedAt,
	}
}

func (r *bookingRow) booking() (*domain.Booking, error) {
	b := r.b
	var err error
	if b.ID, err = uuid.Parse(r.id); err != nil {
		return nil, fmt.Errorf("parse booking id: %w", err)
	}
	if b.AccountID, err = uuid.Parse(r.account); err != nil {
		return nil, fmt.Errorf("parse account id: %w", err)
	}
	if b.VisaTypeID, err = uuid.Parse(r.visaType); err != nil {
		return nil, fmt.Errorf("parse visa_type id: %w", err)
	}
	b.ProcessingSpeed = domain.ProcessingSpeed(r.speed)
	b.Status = domain.BookingStatus(r.status)
	if r.entry != nil {
		et := domain.EntryType(*r.entry)
		b.EntryType = &et
	}
	return &b, nil
}

func scanApplication(row pgx.Row) (*domain.Application, error) {
	var (
		a          domain.Application
		idStr      string
		bookingStr string
		applStr    string
		vtStr      string
		speed      string
		internal   string
		userFacing string
		workerStr  *string
		decision   *string
	)
	err := row.Scan(
		&idStr, &bookingStr, &applStr, &a.ServiceFeePaise, &a.EmbassyFeePaise,
		&a.DestinationCountryCode, &vtStr, &speed, &internal, &userFacing, &workerStr,
		&a.SubmittedToEmbassyAt, &a.DecisionReceivedAt, &decision, &a.DecisionNotes,
		&a.VisaNumber, &a.VisaValidityFrom, &a.VisaValidityTo, &a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}
	if a.ID, err = uuid.Parse(idStr); err != nil {
		return nil, fmt.Errorf("parse application id: %w", err)
	}
	if a.BookingID, err = uuid.Parse(bookingStr); err != nil {
		return nil, fmt.Errorf("parse booking id: %w", err)
	}
	if a.ApplicantID, err = uuid.Parse(applStr); err != nil {
		return nil, fmt.Errorf("parse applicant id: %w", err)
	}
	if a.VisaTypeID, err = uuid.Parse(vtStr); err != nil {
		return nil, fmt.Errorf("parse visa_type id: %w", err)
	}
	a.ProcessingSpeed = domain.ProcessingSpeed(speed)
	a.InternalStatus = domain.ApplicationInternalStatus(internal)
	a.UserFacingStatus = domain.ApplicationUserFacingStatus(userFacing)
	if workerStr != nil {
		wid, err := uuid.Parse(*workerStr)
		if err != nil {
			return nil, fmt.Errorf("parse assigned_worker id: %w", err)
		}
		a.AssignedWorkerID = &wid
	}
	if decision != nil {
		d := domain.DecisionOutcome(*decision)
		a.DecisionOutcome = &d
	}
	return &a, nil
}
