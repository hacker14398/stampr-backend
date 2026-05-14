# 04 — State Machines

Four state machines govern the lifecycle of the core entities: Application (the most complex), Booking, Payment, Refund. They are independent but coordinate through events.

## 4.1 Application — internal state machine

The detailed state machine used by staff. Twenty states across the full lifecycle.

### State definitions

| State | Description |
|-------|-------------|
| `draft` | User has started the application but not yet completed required fields. Editable. |
| `documents_pending` | User has submitted basic info; required documents are still missing or scanning. |
| `payment_pending` | All required documents uploaded and clean; awaiting payment for the parent booking. |
| `payment_completed` | Booking payment captured. Application is queued for internal review. |
| `internal_review` | Worker is reviewing documents. |
| `query_raised_internal` | Worker has flagged an issue and escalated to a manager. Worker cannot proceed alone. |
| `additional_info_requested` | Staff has requested the applicant to upload/correct something. User-facing. |
| `ready_for_submission` | Internal review complete; ready to be physically submitted to embassy/VFS. |
| `submitted_to_embassy` | The application has been handed off to the embassy/VFS. Tracking external. |
| `embassy_processing` | Embassy has acknowledged receipt; awaiting their decision. |
| `decision_received` | Decision back from embassy; about to record outcome. Transient state. |
| `approved` | Embassy approved. Visa pending issuance. |
| `rejected` | Embassy rejected. Triggers service-fee refund eligibility. |
| `visa_issued` | Physical visa stamped or e-visa received from embassy. |
| `delivered` | Visa handed/sent to applicant. |
| `closed` | Terminal state for the happy path. |
| `on_hold` | Admin has paused processing (e.g., applicant dispute, internal investigation). |
| `cancelled` | Withdrawn before submission, by user (draft/docs_pending) or admin. |
| `refund_initiated` | Service-fee refund pushed to Razorpay. |
| `refund_completed` | Refund confirmed by Razorpay webhook. Terminal. |

### Allowed transitions

The transitions matrix below is the canonical source. Any transition not listed is forbidden and must be rejected by the application layer.

```
draft ──────────────► documents_pending
                       │
                       ├──► payment_pending
                       │     │
                       │     ├──► payment_completed
                       │     │     │
                       │     │     └──► internal_review
                       │     │           │
                       │     │           ├──► query_raised_internal
                       │     │           │     │
                       │     │           │     ├──► internal_review (manager unblocks)
                       │     │           │     └──► additional_info_requested
                       │     │           │
                       │     │           ├──► additional_info_requested
                       │     │           │     │
                       │     │           │     └──► internal_review (docs re-uploaded)
                       │     │           │
                       │     │           └──► ready_for_submission
                       │     │                 │
                       │     │                 └──► submitted_to_embassy
                       │     │                       │
                       │     │                       └──► embassy_processing
                       │     │                             │
                       │     │                             └──► decision_received
                       │     │                                   │
                       │     │                                   ├──► approved
                       │     │                                   │     │
                       │     │                                   │     └──► visa_issued
                       │     │                                   │           │
                       │     │                                   │           └──► delivered
                       │     │                                   │                 │
                       │     │                                   │                 └──► closed
                       │     │                                   │
                       │     │                                   └──► rejected
                       │     │                                         │
                       │     │                                         └──► refund_initiated
                       │     │                                               │
                       │     │                                               └──► refund_completed
                       │     │
                       │     └──► cancelled (admin/user, before payment)
                       │
                       └──► cancelled (user, before payment)

Cross-cutting:
- Any state EXCEPT terminal states ────► on_hold (admin only)
- on_hold ────► (previous state) (admin only, reason required)
- Any non-terminal AFTER payment_completed ────► cancelled (admin/manager only, requires refund decision)
- Terminal states: closed, refund_completed, cancelled
```

### Transition rules and required actors

| From | To | Actor | Notes |
|------|----|-------|-------|
| `draft` | `documents_pending` | account | Auto when first doc uploaded |
| `documents_pending` | `payment_pending` | system | When all required docs are clean and account checks out |
| `documents_pending` | `cancelled` | account | User-initiated; reason optional |
| `payment_pending` | `payment_completed` | system | On Razorpay webhook |
| `payment_pending` | `cancelled` | account or admin | Reason required if admin |
| `payment_completed` | `internal_review` | system | Auto when worker picks up or is assigned |
| `internal_review` | `query_raised_internal` | worker, manager | Reason required |
| `query_raised_internal` | `internal_review` | manager | Manager unblocks |
| `internal_review` / `query_raised_internal` | `additional_info_requested` | manager, admin | Reason required, message to applicant |
| `additional_info_requested` | `internal_review` | system | When applicant uploads requested docs and they pass scan |
| `internal_review` | `ready_for_submission` | manager, admin | Sign-off |
| `ready_for_submission` | `submitted_to_embassy` | worker, manager, admin | Reason captures submission method |
| `submitted_to_embassy` | `embassy_processing` | worker, manager, admin | Optional confirmation step |
| `embassy_processing` | `decision_received` | worker, manager, admin | Transient |
| `decision_received` | `approved` | worker, manager, admin | Outcome captured |
| `decision_received` | `rejected` | worker, manager, admin | Outcome captured, decision_notes required |
| `approved` | `visa_issued` | worker, manager, admin | Visa number captured |
| `visa_issued` | `delivered` | worker, manager, admin | Delivery method captured in note |
| `delivered` | `closed` | system or staff | Auto after 14 days, or manual |
| `rejected` | `refund_initiated` | manager, admin | Initiates Razorpay refund |
| `refund_initiated` | `refund_completed` | system | On Razorpay webhook |
| `* (non-terminal)` | `on_hold` | admin | Reason required |
| `on_hold` | (previous non-terminal) | admin | Reason required |
| `* (post-payment, non-terminal)` | `cancelled` | manager, admin | Reason required, refund decision separate |

### Transitions requiring reason

The following transitions require a non-empty `reason` field in `application_state_history`. Application layer must reject the transition if reason is missing:

- → `query_raised_internal`
- → `additional_info_requested`
- → `rejected`
- → `on_hold`
- `on_hold` → *
- → `cancelled` (post-payment only)
- → `refund_initiated`

For every other transition, reason is optional but encouraged for context.

### Terminal states

`closed`, `refund_completed`, `cancelled` (when cancelled with no refund pending). No outgoing transitions from these.

## 4.2 Application — user-facing state mapping

The internal state machine collapses into five user-facing states. Mapping is a static lookup at the API layer and is the same for all account types.

| Internal state | User-facing state |
|----------------|-------------------|
| `draft` | `draft` |
| `documents_pending` | `draft` |
| `payment_pending` | `draft` |
| `payment_completed` | `submitted` |
| `internal_review` | `processing` |
| `query_raised_internal` | `processing` |
| `additional_info_requested` | `processing` *(with a special UI flag: action_required = true)* |
| `ready_for_submission` | `processing` |
| `submitted_to_embassy` | `processing` |
| `embassy_processing` | `processing` |
| `decision_received` | `processing` |
| `approved` | `decision` *(outcome = approved)* |
| `rejected` | `decision` *(outcome = rejected)* |
| `visa_issued` | `decision` |
| `delivered` | `closed` |
| `closed` | `closed` |
| `cancelled` | `closed` |
| `on_hold` | `processing` *(with a flag: on_hold = true, but no internal reason exposed)* |
| `refund_initiated` | `closed` *(with a flag: refund_in_progress = true)* |
| `refund_completed` | `closed` *(with a flag: refunded = true)* |

The `user_facing_status` column on the application is updated by the same code path that updates `internal_status`, kept in sync via a single function call. We don't compute it at read time — that would risk drift between client display and server state.

## 4.3 Booking state machine

Simpler. Six states.

```
draft ──► awaiting_payment ──► paid ──► processing ──► closed
                                 │
                                 └──► cancelled (post-payment, all apps cancelled)

draft ──► cancelled
awaiting_payment ──► cancelled
```

### Transition rules

| From | To | Actor | Trigger |
|------|----|-------|---------|
| `draft` | `awaiting_payment` | system | User initiates payment (Razorpay order created) |
| `awaiting_payment` | `paid` | system | Razorpay webhook confirms capture |
| `awaiting_payment` | `draft` | system | Payment failed or abandoned (>30 min) |
| `paid` | `processing` | system | First application moves out of `payment_completed` |
| `processing` | `closed` | system | All applications in this booking are in terminal states |
| `draft` / `awaiting_payment` | `cancelled` | account | User cancels |
| `paid` / `processing` | `cancelled` | admin | Only via "cancel all applications" admin action |

## 4.4 Payment state machine

```
created ──► attempted ──► captured ──┬──► refunded
                │                    │
                │                    └──► partially_refunded ──► refunded
                │
                └──► failed
```

| State | Description |
|-------|-------------|
| `created` | Razorpay order created; user has not yet paid |
| `attempted` | User initiated payment but it's not yet captured (e.g., 3DS in progress) |
| `captured` | Razorpay confirmed capture |
| `failed` | Payment attempt failed; can retry by creating a new order |
| `partially_refunded` | One or more applications refunded but not all |
| `refunded` | All applications in this payment refunded |

Note: `failed` is terminal for this payment row, but the booking can create a new payment row to retry. Each retry has a fresh `idempotency_key`.

## 4.5 Refund state machine

```
pending ──► processed
   │
   └──► failed
```

Refund is initiated by staff. State transitions are driven by Razorpay webhooks.

| State | Description |
|-------|-------------|
| `pending` | Refund requested at Razorpay; awaiting confirmation |
| `processed` | Razorpay confirmed refund completed |
| `failed` | Razorpay reports refund failure; manual reconciliation needed |

A `failed` refund alerts ops via Sentry + a Slack notification. Admin can manually mark `processed` after reconciliation in Razorpay dashboard, with a mandatory override note captured in audit.

## 4.6 Coordinated transitions

Some state changes are coordinated across machines. These are the cross-machine rules.

### Booking payment ↔ Application
- When booking moves `awaiting_payment` → `paid`, **all** applications in that booking move `payment_pending` → `payment_completed` in the same database transaction.
- If a single application can't transition (e.g., it was cancelled), log it but proceed for the rest.

### Application rejection → Refund flow
- When an application moves to `rejected`, a notification is sent to the applicant. The application becomes refund-eligible but the refund is not auto-initiated — admin/manager must explicitly initiate.
- Once admin initiates: insert `refunds` row (status `pending`), call Razorpay, on success transition application to `refund_initiated`.
- On Razorpay webhook (`refund.processed`): update refund to `processed`, transition application to `refund_completed`.
- If all applications in a booking with paid status are now in `refund_completed`, the parent payment moves to `refunded`. If only some, payment moves to `partially_refunded`.

### Booking closure
- A scheduled job runs hourly to check bookings in `processing` status. If all child applications are in terminal states, transition booking to `closed`.

### `additional_info_requested` re-entry
- When applicant uploads requested documents, the system checks if all required new documents are uploaded and scanned clean. If so, transition application back to `internal_review` automatically.
- The previously-assigned worker remains assigned; this avoids re-queuing work that was already understood.

## 4.7 Implementation notes for Go

State machine logic should live in a single `internal/state/` package, not scattered across handlers.

```go
// internal/state/application.go

type Transition struct {
    From            ApplicationStatus
    To              ApplicationStatus
    AllowedActors   []ActorType
    RequiresReason  bool
}

var applicationTransitions = []Transition{
    {From: Draft, To: DocumentsPending, AllowedActors: []ActorType{Account, System}, RequiresReason: false},
    {From: InternalReview, To: AdditionalInfoRequested, AllowedActors: []ActorType{Manager, Admin}, RequiresReason: true},
    // ... full list
}

func CanTransition(from, to ApplicationStatus, actor ActorType, reason string) error {
    // Validate transition is in the table
    // Validate actor is allowed
    // Validate reason is present if required
    // Return typed error otherwise
}
```

All state-changing service functions accept the transition through this validator first. The validator is the single source of truth — if you change the matrix, you change it here, and tests catch divergence.

### Database-level safety net

In addition to application-level validation, a Postgres trigger on `application_state_history` insert can validate transitions against a lookup table. This is the belt-and-braces guard against application bugs. **Optional for v1; recommended for v2 once the matrix stabilises.**

## 4.8 Diagrams to include in repo

These textual descriptions are the spec. Engineering should also commit visual diagrams (Mermaid, drawio, or similar) to `/docs/diagrams/` for onboarding clarity:

- `application-internal-fsm.md` — Mermaid state diagram of all 20 internal states with transitions
- `application-user-vs-internal.md` — mapping diagram
- `booking-fsm.md`, `payment-fsm.md`, `refund-fsm.md`
- `cross-machine-coordination.md` — sequence diagrams for the three coordination flows in §4.6
