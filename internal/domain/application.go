package domain

import (
	"time"

	"github.com/google/uuid"
)

// ApplicationInternalStatus is the 20-state internal workflow status (DB enum
// `application_internal_status`, spec §4.1).
type ApplicationInternalStatus string

const (
	AppStatusDraft                   ApplicationInternalStatus = "draft"
	AppStatusDocumentsPending        ApplicationInternalStatus = "documents_pending"
	AppStatusPaymentPending          ApplicationInternalStatus = "payment_pending"
	AppStatusPaymentCompleted        ApplicationInternalStatus = "payment_completed"
	AppStatusInternalReview          ApplicationInternalStatus = "internal_review"
	AppStatusQueryRaisedInternal     ApplicationInternalStatus = "query_raised_internal"
	AppStatusAdditionalInfoRequested ApplicationInternalStatus = "additional_info_requested"
	AppStatusReadyForSubmission      ApplicationInternalStatus = "ready_for_submission"
	AppStatusSubmittedToEmbassy      ApplicationInternalStatus = "submitted_to_embassy"
	AppStatusEmbassyProcessing       ApplicationInternalStatus = "embassy_processing"
	AppStatusDecisionReceived        ApplicationInternalStatus = "decision_received"
	AppStatusApproved                ApplicationInternalStatus = "approved"
	AppStatusRejected                ApplicationInternalStatus = "rejected"
	AppStatusVisaIssued              ApplicationInternalStatus = "visa_issued"
	AppStatusDelivered               ApplicationInternalStatus = "delivered"
	AppStatusClosed                  ApplicationInternalStatus = "closed"
	AppStatusOnHold                  ApplicationInternalStatus = "on_hold"
	AppStatusCancelled               ApplicationInternalStatus = "cancelled"
	AppStatusRefundInitiated         ApplicationInternalStatus = "refund_initiated"
	AppStatusRefundCompleted         ApplicationInternalStatus = "refund_completed"
)

// ApplicationUserFacingStatus is the simplified status shown to applicants (DB
// enum `application_user_facing_status`, spec §4.2).
type ApplicationUserFacingStatus string

const (
	AppUserStatusDraft      ApplicationUserFacingStatus = "draft"
	AppUserStatusSubmitted  ApplicationUserFacingStatus = "submitted"
	AppUserStatusProcessing ApplicationUserFacingStatus = "processing"
	AppUserStatusDecision   ApplicationUserFacingStatus = "decision"
	AppUserStatusClosed     ApplicationUserFacingStatus = "closed"
)

// DecisionOutcome is the embassy decision (DB enum `decision_outcome`).
type DecisionOutcome string

const (
	DecisionApproved  DecisionOutcome = "approved"
	DecisionRejected  DecisionOutcome = "rejected"
	DecisionWithdrawn DecisionOutcome = "withdrawn"
)

// Application is one applicant's visa application within a booking (spec §2.6).
// Fees are locked at creation; country/visa type/speed are denormalized from
// the booking for query performance.
type Application struct {
	ID              uuid.UUID
	BookingID       uuid.UUID
	ApplicantID     uuid.UUID
	ServiceFeePaise int64
	EmbassyFeePaise int64

	DestinationCountryCode string
	VisaTypeID             uuid.UUID
	ProcessingSpeed        ProcessingSpeed

	InternalStatus   ApplicationInternalStatus
	UserFacingStatus ApplicationUserFacingStatus

	AssignedWorkerID *uuid.UUID

	SubmittedToEmbassyAt *time.Time
	DecisionReceivedAt   *time.Time
	DecisionOutcome      *DecisionOutcome
	DecisionNotes        *string
	VisaNumber           *string
	VisaValidityFrom     *time.Time
	VisaValidityTo       *time.Time

	CreatedAt time.Time
	UpdatedAt time.Time
}

// ApplicationStateChange is one row of application_state_history, trimmed to
// what readers need.
type ApplicationStateChange struct {
	ToState   ApplicationInternalStatus
	ChangedAt time.Time
}

// ApplicationPreview is the read model behind the filled-form preview: an
// application joined with its applicant, booking options, and catalogue names.
// Enum-valued fields are plain strings because it is display-only.
type ApplicationPreview struct {
	ApplicationID    uuid.UUID
	UserFacingStatus string
	DestinationName  string
	VisaTypeName     string
	ProcessingSpeed  string
	ValidityLabel    *string
	EntryType        *string
	ServiceFeePaise  int64
	EmbassyFeePaise  int64

	FirstName              string
	MiddleName             *string
	LastName               string
	DateOfBirth            time.Time
	Gender                 string
	Nationality            string
	PassportNumberLast4    *string
	PassportExpiryDate     *time.Time
	PassportIssuingCountry *string
	Email                  *string
	Phone                  *string
}
