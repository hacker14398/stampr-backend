package domain

import "time"

// Destination is a country with one or more visa types on the platform
// (spec §2.10). The ISO 3166-1 alpha-3 country_code is the natural identity.
type Destination struct {
	CountryCode    string
	DisplayName    string
	ImageURL       *string
	Description    *string
	IsActive       bool
	PopularityRank *int

	CreatedAt time.Time
	UpdatedAt time.Time
}

// DestinationListItem is the list-view read model: a destination plus the two
// aggregates the browse page needs — how many active visa types it has and the
// cheapest configured total fee (service + embassy) across them.
type DestinationListItem struct {
	Destination
	VisaTypesCount     int
	StartingPricePaise *int64
}
