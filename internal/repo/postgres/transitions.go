package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/state"
)

// Guarded state changes for bookings, applications and payments.
//
// Lock order: every writer locks the booking row first (the aggregate lock),
// then its payment, payment-attempt and application rows. Writers on the same
// booking therefore serialize on one row and cannot deadlock. Every status
// change is validated against internal/state under those locks, and every
// application change writes application_state_history in the same
// transaction (review M1).

// activeAppIndex is the partial unique index enforcing one in-checkout or
// active application per applicant + destination + visa type (000019).
const activeAppIndex = "uq_one_active_app_per_applicant_destination"

// lockBooking selects the booking FOR UPDATE. accountID, when non-nil, scopes
// it to that account. A missing row is ErrNotFound.
func lockBooking(ctx context.Context, tx pgx.Tx, id string, accountID *uuid.UUID) (*domain.Booking, error) {
	var acct any
	if accountID != nil {
		acct = accountID.String()
	}
	q := `SELECT ` + bookingColumns + ` FROM bookings
		WHERE id = $1::uuid AND ($2::uuid IS NULL OR account_id = $2::uuid)
		FOR UPDATE`
	return scanBooking(tx.QueryRow(ctx, q, id, acct))
}

// transitionBooking validates from → to for actor and applies it to a booking
// the caller has locked.
func transitionBooking(ctx context.Context, tx pgx.Tx, id string, from, to domain.BookingStatus, actor state.Actor, reason string) error {
	if err := state.Booking.Can(string(from), string(to), actor, reason); err != nil {
		return fmt.Errorf("%w: %w", repo.ErrInvalidState, err)
	}
	tag, err := tx.Exec(ctx, `
		UPDATE bookings SET status = $3::booking_status
		WHERE id = $1::uuid AND status = $2::booking_status`,
		id, string(from), string(to),
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("%w: booking %s is not %s", repo.ErrInvalidState, id, from)
	}
	return nil
}

// lockedApp is an application row read under FOR UPDATE.
type lockedApp struct {
	id          string
	applicantID string
	status      domain.ApplicationInternalStatus
}

// lockBookingApps locks and returns the booking's applications, oldest first.
func lockBookingApps(ctx context.Context, tx pgx.Tx, bookingID string) ([]lockedApp, error) {
	rows, err := tx.Query(ctx, `
		SELECT id::text, applicant_id::text, internal_status
		FROM applications WHERE booking_id = $1::uuid
		ORDER BY created_at, id
		FOR UPDATE`,
		bookingID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []lockedApp
	for rows.Next() {
		var (
			a  lockedApp
			st string
		)
		if err := rows.Scan(&a.id, &a.applicantID, &st); err != nil {
			return nil, err
		}
		a.status = domain.ApplicationInternalStatus(st)
		out = append(out, a)
	}
	return out, rows.Err()
}

// stateActor is who performs an application transition, for validation and
// the history row.
type stateActor struct {
	actor     state.Actor
	accountID *uuid.UUID // set when actor is ActorAccount
}

var systemActor = stateActor{actor: state.ActorSystem}

func accountActor(id uuid.UUID) stateActor {
	return stateActor{actor: state.ActorAccount, accountID: &id}
}

// transitionApp validates app.status → to for by against the application
// machine and, if allowed, writes the internal and user-facing status and one
// history row. app.status is updated on success.
func transitionApp(ctx context.Context, tx pgx.Tx, app *lockedApp, to domain.ApplicationInternalStatus, by stateActor, reason string) error {
	if err := state.Application.Can(string(app.status), string(to), by.actor, reason); err != nil {
		return fmt.Errorf("%w: %w", repo.ErrInvalidState, err)
	}
	tag, err := tx.Exec(ctx, `
		UPDATE applications SET
			internal_status = $3::application_internal_status,
			user_facing_status = $4::application_user_facing_status
		WHERE id = $1::uuid AND internal_status = $2::application_internal_status`,
		app.id, string(app.status), string(to), string(state.UserFacing(to)),
	)
	if err != nil {
		return mapAppWriteErr(err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("%w: application %s is not %s", repo.ErrInvalidState, app.id, app.status)
	}

	var acct any
	if by.accountID != nil {
		acct = by.accountID.String()
	}
	// clock_timestamp(), not the column default now(): one transaction can
	// move an application twice (draft → payment_pending → payment_completed
	// when a capture pays a rolled-back draft), and readers order history by
	// changed_at, so each step needs its own, later timestamp.
	if _, err := tx.Exec(ctx, `
		INSERT INTO application_state_history
			(application_id, from_state, to_state, changed_by_account_id, changed_by_system, reason, changed_at)
		VALUES ($1::uuid, $2::application_internal_status, $3::application_internal_status, $4::uuid, $5, $6, clock_timestamp())`,
		app.id, string(app.status), string(to), acct, by.actor == state.ActorSystem, nullIfEmpty(reason),
	); err != nil {
		return err
	}
	app.status = to
	return nil
}

// transitionApps moves every app currently in from to to (validated, with
// history). Apps in other states are left alone. Returns how many moved.
func transitionApps(ctx context.Context, tx pgx.Tx, apps []lockedApp, from, to domain.ApplicationInternalStatus, by stateActor, reason string) (int, error) {
	moved := 0
	for i := range apps {
		if apps[i].status != from {
			continue
		}
		if err := transitionApp(ctx, tx, &apps[i], to, by, reason); err != nil {
			return moved, err
		}
		moved++
	}
	return moved, nil
}

// applicantsBusy reports whether any of applicantIDs has an application in one
// of statuses for the destination + visa type on a booking other than
// excludeBookingID (pass "" to exclude none).
func applicantsBusy(ctx context.Context, q querier, applicantIDs []string, country, visaTypeID string,
	statuses []domain.ApplicationInternalStatus, excludeBookingID string,
) (bool, error) {
	if len(applicantIDs) == 0 {
		return false, nil
	}
	st := make([]string, len(statuses))
	for i, s := range statuses {
		st[i] = string(s)
	}
	var exclude any
	if excludeBookingID != "" {
		exclude = excludeBookingID
	}
	var busy bool
	err := q.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM applications
			WHERE applicant_id = ANY($1::uuid[])
			  AND destination_country_code = $2
			  AND visa_type_id = $3::uuid
			  AND internal_status::text = ANY($4::text[])
			  AND ($5::uuid IS NULL OR booking_id <> $5::uuid)
		)`,
		applicantIDs, country, visaTypeID, st, exclude,
	).Scan(&busy)
	return busy, err
}

// mapAppWriteErr maps a violation of the active-application index to
// ErrActiveApplication, and any other write error through mapWriteErr.
func mapAppWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == activeAppIndex {
		return repo.ErrActiveApplication
	}
	return mapWriteErr(err)
}
