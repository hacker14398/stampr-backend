package domain

import (
	"time"

	"github.com/google/uuid"
)

// BookingStatus is the booking lifecycle state (DB enum `booking_status`,
// spec §4.3).
type BookingStatus string

const (
	BookingStatusDraft           BookingStatus = "draft"
	BookingStatusAwaitingPayment BookingStatus = "awaiting_payment"
	BookingStatusPaid            BookingStatus = "paid"
	BookingStatusProcessing      BookingStatus = "processing"
	BookingStatusClosed          BookingStatus = "closed"
	BookingStatusCancelled       BookingStatus = "cancelled"
)

// Booking is an order for one visa type covering one or more applicants
// (spec §2.5). Quote parameters and the total are snapshotted at creation.
type Booking struct {
	ID                     uuid.UUID
	AccountID              uuid.UUID
	DestinationCountryCode string
	VisaTypeID             uuid.UUID
	ProcessingSpeed        ProcessingSpeed
	ValidityLabel          *string
	EntryType              *EntryType
	TotalAmountPaise       int64
	Currency               string
	Status                 BookingStatus
	CancelledAt            *time.Time
	CancellationReason     *string

	CreatedAt time.Time
	UpdatedAt time.Time
}
