package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/repo"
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

	if err := insertBooking(ctx, tx, b); err != nil {
		return mapWriteErr(err)
	}
	for _, a := range apps {
		a.BookingID = b.ID
		if err := insertApplication(ctx, tx, a, b.AccountID); err != nil {
			return mapWriteErr(err)
		}
	}
	return tx.Commit(ctx)
}

func (r *BookingRepo) ReplaceDraft(ctx context.Context, b *domain.Booking, apps []*domain.Application) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	const updateQ = `
		UPDATE bookings SET
			processing_speed = $3::processing_speed, validity_label = $4, entry_type = $5::entry_type,
			total_amount_paise = $6
		WHERE id = $1::uuid AND account_id = $2::uuid
		RETURNING updated_at`
	err = tx.QueryRow(ctx, updateQ,
		b.ID.String(), b.AccountID.String(), string(b.ProcessingSpeed),
		b.ValidityLabel, entryArg(b.EntryType), b.TotalAmountPaise,
	).Scan(&b.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repo.ErrNotFound
		}
		return mapWriteErr(err)
	}

	if _, err := tx.Exec(ctx, `DELETE FROM applications WHERE booking_id = $1::uuid`, b.ID.String()); err != nil {
		return err
	}
	for _, a := range apps {
		a.BookingID = b.ID
		if err := insertApplication(ctx, tx, a, b.AccountID); err != nil {
			return mapWriteErr(err)
		}
	}
	return tx.Commit(ctx)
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

func (r *BookingRepo) Update(ctx context.Context, b *domain.Booking) error {
	const q = `
		UPDATE bookings SET
			status = $3::booking_status, cancelled_at = $4, cancellation_reason = $5,
			total_amount_paise = $6, processing_speed = $7::processing_speed,
			validity_label = $8, entry_type = $9::entry_type
		WHERE id = $1::uuid AND account_id = $2::uuid
		RETURNING updated_at`
	err := r.pool.QueryRow(ctx, q,
		b.ID.String(), b.AccountID.String(), string(b.Status), b.CancelledAt, b.CancellationReason,
		b.TotalAmountPaise, string(b.ProcessingSpeed), b.ValidityLabel, entryArg(b.EntryType),
	).Scan(&b.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repo.ErrNotFound
		}
		return mapWriteErr(err)
	}
	return nil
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
// application_state_history, attributed to the creating account.
func insertApplication(ctx context.Context, q querier, a *domain.Application, accountID uuid.UUID) error {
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
	var (
		b       domain.Booking
		idStr   string
		acctStr string
		vtStr   string
		speed   string
		entry   *string
		status  string
	)
	err := row.Scan(
		&idStr, &acctStr, &b.DestinationCountryCode, &vtStr, &speed, &b.ValidityLabel, &entry,
		&b.TotalAmountPaise, &b.Currency, &status, &b.CancelledAt, &b.CancellationReason,
		&b.CreatedAt, &b.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}
	if b.ID, err = uuid.Parse(idStr); err != nil {
		return nil, fmt.Errorf("parse booking id: %w", err)
	}
	if b.AccountID, err = uuid.Parse(acctStr); err != nil {
		return nil, fmt.Errorf("parse account id: %w", err)
	}
	if b.VisaTypeID, err = uuid.Parse(vtStr); err != nil {
		return nil, fmt.Errorf("parse visa_type id: %w", err)
	}
	b.ProcessingSpeed = domain.ProcessingSpeed(speed)
	b.Status = domain.BookingStatus(status)
	if entry != nil {
		et := domain.EntryType(*entry)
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
