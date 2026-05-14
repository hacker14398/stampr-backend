# 01 — Overview & Scope

## 1.1 Product summary

The Visa Application Portal is a B2C and B2B web platform that helps users discover visa destinations, complete visa applications online, pay associated fees, track application status, and manage their visa documents. The platform is operated as a hybrid service: most applications are processed manually by an in-house operations team (or external consultants who submit to embassies and VFS centres), with the architecture designed to plug in direct e-visa API integrations on a per-country basis as those become available.

Two surfaces are delivered:

1. **User Portal** — for individuals and businesses applying for visas.
2. **Admin Panel** — for internal staff (Admin, Manager, Worker roles) to review documents, manage applications, handle bookings, content, refunds, and reporting.

The platform launches India-first, with INR-only pricing, MSG91 for OTP SMS, Razorpay for payments, and ap-south-1 (Mumbai) AWS region for data residency. International expansion is a future concern; the data model is currency-aware to keep this open.

## 1.2 Glossary

These terms are used consistently throughout the document. Where the original vendor proposal used a term loosely (e.g. "booking"), the definition below is the binding one.

| Term | Definition |
|------|------------|
| **Account** | The login-holder. Either an Individual account (defaults to first applicant) or a Business account (manages applicants on behalf of employees/clients). |
| **Applicant** | A person for whom a visa is being applied. Has a profile of reusable documents. One account can manage many applicants. |
| **Profile** | The set of reusable applicant-level data and documents (passport, photo, address proof, etc.). |
| **Booking** | A payment + management container. One booking is always for exactly one country and one visa type. Contains one or more applications. |
| **Application** | A single visa application for one applicant for one country for one visa type. The atomic unit of work for the operations team. |
| **Destination** | A country with one or more visa types available on the platform. |
| **Visa Type** | A specific visa category for a destination (e.g. Schengen Tourist, Schengen Business, USA B1, USA B2). |
| **Processing Speed** | Service tier: Normal / Express / Super-Express. Affects price and SLA. |
| **Service Fee** | The amount retained by the platform per application. Configurable per (country × visa type × processing speed). |
| **Embassy Fee** | The amount passed through to the embassy/VFS. Configurable, non-refundable to applicants once remitted. |
| **Worker** | Internal staff who reviews documents and updates application status. Specialised by country/region. |
| **Manager** | Internal staff with permissions to assign work, configure destinations and pricing, issue refunds, view reports. |
| **Admin** | Internal staff with full system access including staff user management. |
| **Partner** | (v2) External consultant organisation that handles embassy submission. Not modelled in v1 UI but reserved in schema. |
| **Audit Log** | Append-only record of every state-changing action by any actor. Immutable. |
| **State History** | Per-application timeline of status transitions. Same underlying capture as audit log; different consumer. |

## 1.3 In scope (v1)

### User-facing
- Email + phone signup, OTP phone verification, password login, password reset (with OTP confirmation)
- Account types: Individual, Business (B2B portal with GST invoicing)
- Multiple applicants under one account (family for Individual, employees/clients for Business)
- Profile management with document reuse and staleness flags
- Destination catalogue with search and auto-suggest
- Booking creation: pick country → visa type → processing speed → add applicants → upload trip-specific documents → pay
- Razorpay single-transaction payment for the entire booking
- Application status tracking with simplified user-facing states
- In-app notification centre with polling for unread count
- Email + SMS notifications for key events
- Document upload with virus scanning and passport MRZ OCR
- Passport expiry alerts at 6 months
- Static content pages: FAQ, blog/articles, About, Contact, Privacy, T&C, Cookies
- DPDP-compliant consent capture, data export, erasure request

### Admin-facing
- Separate admin login (different subdomain, mandatory TOTP 2FA)
- Three-role RBAC: Admin, Manager, Worker
- Worker queue with country-specialisation routing, both auto-assign and manual-assign modes
- Application detail view with document review, state transition, internal notes
- Detailed internal state machine (12+ states) mapped to simplified user-facing view
- Booking and invoice management
- Destination + visa type + pricing matrix CRUD
- Content management for FAQ, blog, testimonials
- Refund initiation (admin and manager only)
- Reporting: revenue, application volume, conversion, worker throughput
- Audit log search and export

### Infrastructure & non-functional
- Single EC2 production deploy at launch, containerised for Fargate migration
- Postgres on RDS Mumbai with daily snapshots
- Redis on ElastiCache for sessions, queue, rate limits
- S3 with KMS encryption for documents
- CloudFront for frontend and static assets
- Route 53 + ACM for DNS and TLS
- GitHub Actions CI/CD with manual approval for prod
- Sentry for error tracking, CloudWatch for logs/metrics/alerts
- Field-level encryption for passport number, MRZ data, PAN, Aadhaar, bank account
- Append-only audit log, 1-year retention
- Rate limiting per endpoint, Razorpay webhook signature verification, idempotency keys on payment creation

## 1.4 Out of scope (v1, deferred to v2 or later)

These items are explicitly **not** being built in v1. Each is tracked in [section 12](./12-open-items-and-roadmap.md).

- Direct e-visa API integrations (architecture supports it; no country wired up at launch)
- External partner logins (`partners` table reserved, no UI)
- Real-time WebSocket notifications (polling only)
- Self-serve refund flow (admin-initiated only)
- Automated SLA alerting (state history captured; alerting logic deferred)
- PDF download of filled application form (preview-only modal in v1)
- Device fingerprinting and velocity-based fraud detection
- Multi-currency support (INR-only)
- Multi-region S3 replication (single Mumbai region)
- PITR on Postgres (daily snapshots only)
- Automated secrets rotation
- 2FA for end users (admin only)
- VPN/IP allowlist for admin panel
- Self-hosted observability stack (using CloudWatch + Sentry SaaS)
- Mobile apps (responsive web only)
- Per-tenant isolation for Business accounts (logical separation only)

## 1.5 Out of scope (always — explicit non-goals)

- The platform does not handle physical document collection, biometric appointments, or visa stamping. Those remain user/partner responsibilities offline.
- The platform does not guarantee visa approval. All decisions rest with the issuing authority.
- The platform does not provide travel insurance, hotel/flight bookings, or other travel services.

## 1.6 Success criteria for v1

- A new user can sign up, create one booking with one applicant, upload documents, pay, and see status updates through to a decision.
- A Worker can pick up an unassigned application matching their country specialisation, review docs, request additional info, and transition through to a decision.
- A Manager can configure a new destination + visa type + pricing matrix and have it appear live within 5 minutes of save.
- An Admin can issue a refund (service-fee portion) on a rejected application and see it reflected in Razorpay within 24 hours.
- All payment flows are idempotent and reconcile cleanly against Razorpay's reports.
- A DPDP erasure request can be honoured within 30 days with retained financial records correctly anonymised.

## 1.7 Reference architecture context

This system replaces (in concept) what tools like Atlys, OnArrival, Stamp This Passport, and the underlying visa-aggregation portion of Visaafy.com provide. Vendor patterns drawn from while shaping this spec:

- **Account ≠ Applicant** separation: Atlys, Stamp.
- **B2B portal as separate flow**: VFS Global, BLS International.
- **Profile-based document reuse**: Atlys, OnArrival.
- **Country-specialised workers**: industry standard across consultancies.
- **State machine with internal vs user-facing views**: VFS Global's tracking portal does this implicitly.

## 1.8 Document ownership and change process

This document is the source of truth. Changes require:

1. An issue or RFC describing the proposed change.
2. Review by at least one engineer and the product owner.
3. Update to this document with a version bump in the change log.
4. Communication to the team in the agreed channel.

Out-of-band changes — making something work differently in code without updating the spec — are explicitly disallowed and will create technical debt that becomes very hard to unwind.
