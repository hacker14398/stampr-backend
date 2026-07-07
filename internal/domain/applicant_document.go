package domain

import (
	"time"

	"github.com/google/uuid"
)

// ApplicantDocType is the kind of applicant identity document (DB enum
// `applicant_doc_type`, spec §2.3).
type ApplicantDocType string

const (
	ApplicantDocPassportScan  ApplicantDocType = "passport_scan"
	ApplicantDocPhoto         ApplicantDocType = "photo"
	ApplicantDocAddressProof  ApplicantDocType = "address_proof"
	ApplicantDocEmploymentLtr ApplicantDocType = "employment_letter"
	ApplicantDocBankStatement ApplicantDocType = "bank_statement"
	ApplicantDocITR           ApplicantDocType = "itr"
	ApplicantDocPANCard       ApplicantDocType = "pan_card"
	ApplicantDocAadhaar       ApplicantDocType = "aadhaar"
	ApplicantDocEducationCert ApplicantDocType = "education_certificate"
)

// DocumentOCRStatus is the OCR lifecycle of a document (DB enum
// `document_ocr_status`, spec §7.6). OCR is deferred; the column defaults to
// not_applicable until the passport-OCR slice drives it.
type DocumentOCRStatus string

const (
	DocumentOCRNotApplicable DocumentOCRStatus = "not_applicable"
	DocumentOCRPending       DocumentOCRStatus = "pending"
	DocumentOCRComplete      DocumentOCRStatus = "complete"
	DocumentOCRFailed        DocumentOCRStatus = "failed"
)

// ApplicantDocument is an identity file attached to an applicant (spec §2.3).
// Its current storage bucket is derived from ScanStatus. OCRData is the
// encrypted OCR result (nil until the OCR slice populates it). ScanStatus
// reuses DocumentScanStatus (defined with application_documents).
type ApplicantDocument struct {
	ID                    uuid.UUID
	ApplicantID           uuid.UUID
	DocumentType          ApplicantDocType
	S3Key                 string
	OriginalFilename      string
	MimeType              string
	FileSizeBytes         int64
	UploadedAt            time.Time
	ScanStatus            DocumentScanStatus
	ScanCompletedAt       *time.Time
	OCRStatus             DocumentOCRStatus
	OCRCompletedAt        *time.Time
	OCRData               []byte
	VerifiedByStaffUserID *uuid.UUID
	VerifiedAt            *time.Time
	IsActive              bool
}
