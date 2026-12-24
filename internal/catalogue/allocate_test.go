package catalogue

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

func sum(v []int64) int64 {
	var n int64
	for _, x := range v {
		n += x
	}
	return n
}

func TestAllocate(t *testing.T) {
	cases := []struct {
		name    string
		amount  int64
		weights []int64
		want    []int64
	}{
		{"even split", 90000, []int64{300000, 150000}, []int64{60000, 30000}},
		{"remainder to largest fraction", 7, []int64{3, 3, 4}, []int64{2, 2, 3}},
		{"ties go to the earlier line", 2, []int64{5, 5, 5}, []int64{1, 1, 0}},
		{"largest remainder wins over order", 53666, []int64{333333, 333333, 100001}, []int64{23333, 23333, 7000}},
		{"zero amount", 0, []int64{100, 200}, []int64{0, 0}},
		{"zero weights", 10, []int64{0, 0}, []int64{0, 0}},
		{"full discount", 300, []int64{100, 200}, []int64{100, 200}},
		{"zero-fee line gets nothing", 7, []int64{0, 10, 3}, []int64{0, 5, 2}},
		{"huge values do not overflow", 4_000_000_000_000_000_000, []int64{4_000_000_000_000_000_000, 4_000_000_000_000_000_000},
			[]int64{2_000_000_000_000_000_000, 2_000_000_000_000_000_000}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := allocate(c.amount, c.weights)
			if sum(c.weights) != 0 && sum(got) != c.amount {
				t.Fatalf("shares %v sum to %d, want %d", got, sum(got), c.amount)
			}
			for i := range got {
				if got[i] < 0 || got[i] > c.weights[i] {
					t.Fatalf("share %d = %d outside [0, %d]", i, got[i], c.weights[i])
				}
			}
			if c.want != nil {
				for i := range c.want {
					if got[i] != c.want[i] {
						t.Fatalf("got %v, want %v", got, c.want)
					}
				}
			}
		})
	}
}

// TestAllocateNegativeWeight: fees are never negative, but if one were it
// counts as zero instead of wrapping around to a huge unsigned weight.
func TestAllocateNegativeWeight(t *testing.T) {
	got := allocate(7, []int64{-5, 10, 3})
	want := []int64{0, 5, 2}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

// TestAllocateProperties checks the sum and bound invariants over many inputs.
func TestAllocateProperties(t *testing.T) {
	for n := 1; n <= 7; n++ {
		for seed := int64(1); seed <= 200; seed++ {
			weights := make([]int64, n)
			for i := range weights {
				weights[i] = (seed*7919 + int64(i)*104729) % 500001
			}
			total := sum(weights)
			for _, pct := range []int64{1, 3, 7, 13, 33, 50, 99, 100} {
				amount := total * pct / 100
				got := allocate(amount, weights)
				if total > 0 && sum(got) != amount {
					t.Fatalf("weights %v amount %d: shares %v sum to %d", weights, amount, got, sum(got))
				}
				for i := range got {
					if got[i] < 0 || got[i] > weights[i] {
						t.Fatalf("weights %v amount %d: share %d = %d", weights, amount, i, got[i])
					}
				}
			}
		}
	}
}

type fakeVisaTypes struct {
	repo.VisaTypeRepo
	vt *domain.VisaType
}

func (f fakeVisaTypes) GetByCountryAndCode(context.Context, string, string) (*domain.VisaType, error) {
	return f.vt, nil
}

type fakePricing struct {
	repo.PricingRepo
	rows []*domain.PricingEntry
}

func (f fakePricing) ListByVisaType(context.Context, uuid.UUID) ([]*domain.PricingEntry, error) {
	return f.rows, nil
}

// TestQuoteAllocatesGroupDiscount (H7): every line carries its share of the
// group discount and the lines' net amounts add up to the quote total.
func TestQuoteAllocatesGroupDiscount(t *testing.T) {
	vt := &domain.VisaType{ID: uuid.New(), CountryCode: "ZZQ", Code: "tour"}
	minApplicants, pct := 3, 7
	row := func(band domain.AgeBand, svc, emb int64) *domain.PricingEntry {
		return &domain.PricingEntry{
			ProcessingSpeed: domain.ProcessingSpeedNormal, AgeBand: band, ServiceFeePaise: svc, EmbassyFeePaise: emb,
			MinApplicantsForGroupDiscount: &minApplicants, GroupDiscountPercent: &pct, IsActive: true,
		}
	}
	svc := NewService(nil, fakeVisaTypes{vt: vt},
		fakePricing{rows: []*domain.PricingEntry{row(domain.AgeBandAdult, 333333, 700001), row(domain.AgeBandMinor, 100001, 400000)}},
		time.Minute)

	q, err := svc.Quote(context.Background(), "ZZQ", "tour", QuoteInput{
		ProcessingSpeed: domain.ProcessingSpeedNormal,
		Applicants:      []QuoteApplicant{{domain.AgeBandAdult}, {domain.AgeBandAdult}, {domain.AgeBandMinor}},
	})
	if err != nil {
		t.Fatalf("quote: %v", err)
	}
	if q.GroupDiscountPaise != 53666 {
		t.Fatalf("discount = %d, want 53666", q.GroupDiscountPaise)
	}
	var net, shares int64
	for _, li := range q.LineItems {
		net += li.NetServiceFeePaise() + li.EmbassyFeePaise
		shares += li.GroupDiscountPaise
		if li.TotalPaise != li.ServiceFeePaise+li.EmbassyFeePaise {
			t.Fatalf("line total %d is not the list price", li.TotalPaise)
		}
	}
	if shares != q.GroupDiscountPaise || net != q.TotalPaise {
		t.Fatalf("shares %d / net %d; want %d / %d", shares, net, q.GroupDiscountPaise, q.TotalPaise)
	}

	// Below the group size there is no discount to allocate.
	q, err = svc.Quote(context.Background(), "ZZQ", "tour", QuoteInput{
		ProcessingSpeed: domain.ProcessingSpeedNormal,
		Applicants:      []QuoteApplicant{{domain.AgeBandAdult}},
	})
	if err != nil {
		t.Fatalf("quote: %v", err)
	}
	if q.GroupDiscountPaise != 0 || q.LineItems[0].GroupDiscountPaise != 0 || q.TotalPaise != 1033334 {
		t.Fatalf("single applicant quote = %+v", q)
	}
}
