package repo

import (
	"context"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// DestinationListParams filters and paginates the destination list. An empty
// Cursor starts from the first page; Limit is clamped by the repo.
type DestinationListParams struct {
	Search      string // substring match on display name / country code
	PopularOnly bool   // only ranked destinations, best-ranked first
	Limit       int
	Cursor      string // opaque keyset cursor from a prior page
}

// DestinationRepo reads the (global, unscoped) destinations catalogue. Only
// active destinations are ever returned.
type DestinationRepo interface {
	// List returns a page of destinations with their derived aggregates and the
	// cursor for the next page (empty when there are no more).
	List(ctx context.Context, p DestinationListParams) (items []*domain.DestinationListItem, nextCursor string, err error)
	// Suggest returns up to a small fixed number of active destinations matching
	// the query, for auto-complete.
	Suggest(ctx context.Context, q string) ([]*domain.Destination, error)
	// GetByCode returns one active destination, or ErrNotFound.
	GetByCode(ctx context.Context, countryCode string) (*domain.Destination, error)
}
