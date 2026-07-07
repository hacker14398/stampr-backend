package domain

import (
	"time"

	"github.com/google/uuid"
)

// DocumentScanStatus is the antivirus-scan lifecycle of a stored document (DB
// enum `document_scan_status`, spec §7.2).
type DocumentScanStatus string

const (
	DocumentScanPending  DocumentScanStatus = "pending"
	DocumentScanClean    DocumentScanStatus = "clean"
	DocumentScanInfected DocumentScanStatus = "infected"
	DocumentScanError    DocumentScanStatus = "error"
)

// ApplicationDocType is the kind of per-application supporting document (DB enum
// `application_doc_type`, spec §2.7).
type ApplicationDocType string

const (
	AppDocTravelItinerary   ApplicationDocType = "travel_itinerary"
	AppDocHotelBooking      ApplicationDocType = "hotel_booking"
	AppDocFlightBooking     ApplicationDocType = "flight_booking"
	AppDocInvitationLetter  ApplicationDocType = "invitation_letter"
	AppDocCoverLetter       ApplicationDocType = "cover_letter"
	AppDocSponsorDocuments  ApplicationDocType = "sponsor_documents"
	AppDocAdditionalSupport ApplicationDocType = "additional_supporting"
)

// ApplicationDocument is a supporting file attached to an application (spec
// §2.7). Its current storage bucket is derived from ScanStatus rather than
// persisted; the S3 key is stable across the raw→clean/quarantine move.
type ApplicationDocument struct {
	ID                    uuid.UUID
	ApplicationID         uuid.UUID
	DocumentType          ApplicationDocType
	S3Key                 string
	OriginalFilename      string
	MimeType              string
	FileSizeBytes         int64
	UploadedAt            time.Time
	ScanStatus            DocumentScanStatus
	ScanCompletedAt       *time.Time
	VerifiedByStaffUserID *uuid.UUID
	VerifiedAt            *time.Time
	IsActive              bool
}
