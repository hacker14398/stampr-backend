package session

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

// AccountRevoker signs an account out of one kind of login. *Store (cookie
// sessions) and *token.Store (mobile token logins) satisfy it.
type AccountRevoker interface {
	DeleteAllForAccount(ctx context.Context, accountID uuid.UUID) error
	// DeleteOthersForAccount keeps the login whose id is keepID (a cookie
	// session id or a token login id; ids of the two kinds never collide).
	DeleteOthersForAccount(ctx context.Context, accountID uuid.UUID, keepID string) error
}

// Revokers fans a revocation out to every kind of login, so a password reset
// signs the account out of the web and every mobile device, and a password
// change keeps only the caller's own login. Every store is tried even if one
// fails; the errors are joined.
type Revokers []AccountRevoker

// DeleteAllForAccount revokes every login of the account in every store.
func (rs Revokers) DeleteAllForAccount(ctx context.Context, accountID uuid.UUID) error {
	var errs []error
	for _, r := range rs {
		if err := r.DeleteAllForAccount(ctx, accountID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// DeleteOthersForAccount revokes every login of the account except keepID.
func (rs Revokers) DeleteOthersForAccount(ctx context.Context, accountID uuid.UUID, keepID string) error {
	var errs []error
	for _, r := range rs {
		if err := r.DeleteOthersForAccount(ctx, accountID, keepID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
