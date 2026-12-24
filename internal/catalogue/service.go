// Package catalogue implements the public, no-auth catalogue: browsing
// destinations and visa types (spec §5.5) and computing a price quote from the
// pricing matrix. All data is global reference data — there is no account
// scoping. Reads compose the three catalogue repos; the quote endpoint resolves
// the most specific active pricing row per applicant and applies any group
// discount.
package catalogue

import (
	"context"
	"errors"
	"math/bits"
	"sort"
	"time"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

// currencyINR is the only supported currency in v1 (spec §2.17.1).
const currencyINR = "INR"

// Service runs the catalogue read + quote flows.
type Service struct {
	destinations repo.DestinationRepo
	visaTypes    repo.VisaTypeRepo
	pricing      repo.PricingRepo
	quoteTTL     time.Duration
}

// NewService returns a catalogue service. quoteTTL is how long an issued quote
// stays valid.
func NewService(destinations repo.DestinationRepo, visaTypes repo.VisaTypeRepo, pricing repo.PricingRepo, quoteTTL time.Duration) *Service {
	return &Service{destinations: destinations, visaTypes: visaTypes, pricing: pricing, quoteTTL: quoteTTL}
}

// ListInput filters the destination list.
type ListInput struct {
	Search      string
	PopularOnly bool
	Limit       int
	Cursor      string
}

// ListResult is a page of destinations.
type ListResult struct {
	Items      []*domain.DestinationListItem
	NextCursor string
	HasMore    bool
}

// ListDestinations returns a page of active destinations with derived aggregates.
func (s *Service) ListDestinations(ctx context.Context, in ListInput) (*ListResult, error) {
	items, next, err := s.destinations.List(ctx, repo.DestinationListParams{
		Search:      in.Search,
		PopularOnly: in.PopularOnly,
		Limit:       in.Limit,
		Cursor:      in.Cursor,
	})
	if err != nil {
		if errors.Is(err, repo.ErrInvalidCursor) {
			return nil, apierr.ValidationFailed("invalid cursor",
				[]apierr.FieldDetail{{Field: "cursor", Issue: "malformed"}})
		}
		return nil, err
	}
	return &ListResult{Items: items, NextCursor: next, HasMore: next != ""}, nil
}

// Suggest returns up to 8 active destinations matching q.
func (s *Service) Suggest(ctx context.Context, q string) ([]*domain.Destination, error) {
	return s.destinations.Suggest(ctx, q)
}

// DestinationDetail is a destination together with its active visa types.
type DestinationDetail struct {
	Destination *domain.Destination
	VisaTypes   []*domain.VisaType
}

// GetDestination returns the active destination and its active visa types.
func (s *Service) GetDestination(ctx context.Context, countryCode string) (*DestinationDetail, error) {
	dest, err := s.destinations.GetByCode(ctx, countryCode)
	if err != nil {
		return nil, notFound(err, "destination not found")
	}
	visaTypes, err := s.visaTypes.ListByCountry(ctx, countryCode)
	if err != nil {
		return nil, err
	}
	return &DestinationDetail{Destination: dest, VisaTypes: visaTypes}, nil
}

// VisaTypeDetail is a visa type together with its active pricing matrix.
type VisaTypeDetail struct {
	VisaType *domain.VisaType
	Pricing  []*domain.PricingEntry
}

// GetVisaType returns the active visa type and its active pricing rows.
func (s *Service) GetVisaType(ctx context.Context, countryCode, code string) (*VisaTypeDetail, error) {
	vt, err := s.visaTypes.GetByCountryAndCode(ctx, countryCode, code)
	if err != nil {
		return nil, notFound(err, "visa type not found")
	}
	pricing, err := s.pricing.ListByVisaType(ctx, vt.ID)
	if err != nil {
		return nil, err
	}
	return &VisaTypeDetail{VisaType: vt, Pricing: pricing}, nil
}

// QuoteApplicant is one person on a quote request.
type QuoteApplicant struct {
	AgeBand domain.AgeBand
}

// QuoteInput describes the hypothetical booking to price.
type QuoteInput struct {
	ProcessingSpeed domain.ProcessingSpeed
	ValidityLabel   *string
	EntryType       *domain.EntryType
	Applicants      []QuoteApplicant
}

// QuoteLineItem is the per-applicant fee breakdown. ServiceFeePaise and
// TotalPaise are list prices; GroupDiscountPaise is this line's share of the
// quote's group discount, so the lines' net amounts sum exactly to the quote
// total.
type QuoteLineItem struct {
	AgeBand            domain.AgeBand
	ServiceFeePaise    int64
	EmbassyFeePaise    int64
	TotalPaise         int64
	GroupDiscountPaise int64
}

// NetServiceFeePaise is the service fee after this line's discount share: the
// amount a booking locks onto the application (and the most a per-application
// refund can return).
func (li QuoteLineItem) NetServiceFeePaise() int64 {
	return li.ServiceFeePaise - li.GroupDiscountPaise
}

// QuoteResult is a priced quote. All amounts are in paise.
type QuoteResult struct {
	CountryCode        string
	VisaTypeCode       string
	ProcessingSpeed    domain.ProcessingSpeed
	ValidityLabel      *string
	EntryType          *domain.EntryType
	LineItems          []QuoteLineItem
	SubtotalPaise      int64
	GroupDiscountPaise int64
	TotalPaise         int64
	Currency           string
	QuoteValidUntil    time.Time
}

// Quote prices a hypothetical booking. For each applicant it resolves the most
// specific active pricing row matching the requested speed/validity/entry and
// the applicant's age band, then applies any qualifying group discount to the
// service-fee portion.
func (s *Service) Quote(ctx context.Context, countryCode, code string, in QuoteInput) (*QuoteResult, error) {
	vt, err := s.visaTypes.GetByCountryAndCode(ctx, countryCode, code)
	if err != nil {
		return nil, notFound(err, "visa type not found")
	}
	rows, err := s.pricing.ListByVisaType(ctx, vt.ID)
	if err != nil {
		return nil, err
	}

	res := &QuoteResult{
		CountryCode:     vt.CountryCode,
		VisaTypeCode:    vt.Code,
		ProcessingSpeed: in.ProcessingSpeed,
		ValidityLabel:   in.ValidityLabel,
		EntryType:       in.EntryType,
		LineItems:       make([]QuoteLineItem, 0, len(in.Applicants)),
		Currency:        currencyINR,
		QuoteValidUntil: time.Now().UTC().Add(s.quoteTTL),
	}

	var serviceFeeTotal int64
	discountPercent := 0
	for _, ap := range in.Applicants {
		row := bestPricingMatch(rows, in, ap.AgeBand)
		if row == nil {
			return nil, apierr.ValidationFailed("no pricing configured for the requested options",
				[]apierr.FieldDetail{{Field: "processing_speed", Issue: "no matching price for one or more applicants"}})
		}
		li := QuoteLineItem{
			AgeBand:         ap.AgeBand,
			ServiceFeePaise: row.ServiceFeePaise,
			EmbassyFeePaise: row.EmbassyFeePaise,
			TotalPaise:      row.ServiceFeePaise + row.EmbassyFeePaise,
		}
		res.LineItems = append(res.LineItems, li)
		res.SubtotalPaise += li.TotalPaise
		serviceFeeTotal += row.ServiceFeePaise

		// A row qualifies its group discount when the party is large enough.
		if row.GroupDiscountPercent != nil && row.MinApplicantsForGroupDiscount != nil &&
			len(in.Applicants) >= *row.MinApplicantsForGroupDiscount && *row.GroupDiscountPercent > discountPercent {
			discountPercent = *row.GroupDiscountPercent
		}
	}

	if discountPercent > 0 {
		res.GroupDiscountPaise = serviceFeeTotal * int64(discountPercent) / 100
		weights := make([]int64, len(res.LineItems))
		for i, li := range res.LineItems {
			weights[i] = li.ServiceFeePaise
		}
		for i, share := range allocate(res.GroupDiscountPaise, weights) {
			res.LineItems[i].GroupDiscountPaise = share
		}
	}
	res.TotalPaise = res.SubtotalPaise - res.GroupDiscountPaise
	return res, nil
}

// allocate splits amount across lines in proportion to weights, in whole
// paise, by the largest-remainder method: each line gets the floor of its
// exact share, and the paise left over go one each to the lines with the
// largest remainders (ties to the earlier line). The shares sum exactly to
// amount, and no share exceeds its weight when amount <= sum(weights). The
// result depends only on the inputs and their order, so re-pricing the same
// booking gives the same split.
func allocate(amount int64, weights []int64) []int64 {
	shares := make([]int64, len(weights))
	// Negative weights count as zero, so every conversion below is of a
	// non-negative value.
	weight := func(w int64) uint64 {
		if w <= 0 {
			return 0
		}
		return uint64(w) // #nosec G115 -- w > 0
	}
	var total uint64
	for _, w := range weights {
		total += weight(w)
	}
	if amount <= 0 || total == 0 {
		return shares
	}
	type rem struct {
		i int
		r uint64
	}
	rems := make([]rem, len(weights))
	var given int64
	for i, w := range weights {
		// amount*w/total in 128 bits, so large fees cannot overflow.
		// amount > 0 here, and q <= amount because weight(w) <= total.
		hi, lo := bits.Mul64(uint64(amount), weight(w)) // #nosec G115 -- amount > 0
		q, r := bits.Div64(hi, lo, total)
		shares[i] = int64(q) // #nosec G115 -- q <= amount
		given += int64(q)    // #nosec G115 -- q <= amount
		rems[i] = rem{i, r}
	}
	sort.SliceStable(rems, func(a, b int) bool { return rems[a].r > rems[b].r })
	for k := 0; given < amount; k++ {
		shares[rems[k].i]++
		given++
	}
	return shares
}

// bestPricingMatch returns the most specific active pricing row for one
// applicant, or nil if none matches. A row matches a nullable dimension when its
// value is NULL (applies to all) or equals the requested value; a request that
// omits a dimension only matches "applies to all" rows. More specific rows
// (non-NULL dimensions) win over broader ones.
func bestPricingMatch(rows []*domain.PricingEntry, in QuoteInput, ageBand domain.AgeBand) *domain.PricingEntry {
	var best *domain.PricingEntry
	bestScore := -1
	for _, row := range rows {
		if row.ProcessingSpeed != in.ProcessingSpeed || row.AgeBand != ageBand {
			continue
		}
		if !matchesDimension(row.ValidityLabel, in.ValidityLabel) {
			continue
		}
		if !matchesEntry(row.EntryType, in.EntryType) {
			continue
		}
		score := 0
		if row.ValidityLabel != nil {
			score++
		}
		if row.EntryType != nil {
			score++
		}
		if score > bestScore {
			best, bestScore = row, score
		}
	}
	return best
}

func matchesDimension(rowVal, reqVal *string) bool {
	if rowVal == nil {
		return true // applies to all
	}
	return reqVal != nil && *rowVal == *reqVal
}

func matchesEntry(rowVal, reqVal *domain.EntryType) bool {
	if rowVal == nil {
		return true // applies to all
	}
	return reqVal != nil && *rowVal == *reqVal
}

func notFound(err error, msg string) error {
	if errors.Is(err, repo.ErrNotFound) {
		return apierr.NotFound(msg)
	}
	return err
}
