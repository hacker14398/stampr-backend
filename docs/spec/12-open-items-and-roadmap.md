# 12 — Open Items & v2 Roadmap

This section consolidates every decision deferred, every assumption pending validation, and every feature explicitly out of v1 scope. It is the canonical place to look when asking "what about X?"

## 12.1 Decisions deferred during spec authoring

These items came up during requirements rounds but were deliberately deferred. They are not blockers; the rest of the system is designed to accommodate any reasonable choice later.

| ID | Item | Source | Resolution path |
|----|------|--------|-----------------|
| DEF-01 | Domain name | Round 4 | Acquire before pre-launch checklist. Suggested registrars: Route 53 or Namecheap. |
| DEF-02 | Specific staff org structure | Round 2 | Hire/appoint before launch. Initial: 1 admin (founder), 1–2 workers. |
| DEF-03 | Grievance Officer identity | Round 5 | Appoint before launch. Default: Pvt Ltd director. |
| DEF-04 | TRAI DLT entity registration | Round 3 | Required for MSG91 production. Apply 2–3 weeks ahead. |
| DEF-05 | SAC code for invoice (visa consultancy) | Round 5 | Default 998599 or 9985 — confirm with chartered accountant during GSTIN application. |
| DEF-06 | Pentest vendor and budget | Section 09 | Budget ₹50k–100k. Sample vendors: Lucideus, NII Consulting, Astra. |
| DEF-07 | Status page tool | Section 10 | Pick between Statuspage and BetterStack at pre-launch. |
| DEF-08 | Specific list of launch countries | Section 01 | Recommend 5–10 high-volume Indian outbound destinations (Schengen, USA, UK, Singapore, Thailand, UAE, Sri Lanka, Malaysia). |
| DEF-09 | Consent text wording | Section 09 | Drafted by legal counsel before launch; we provide the data shape (`consents` table) and version-snapshot mechanism. |

## 12.2 Launch blockers (explicit checklist of show-stoppers)

These are items where, if not done, you cannot legally or operationally accept production users.

- ✋ Pvt Ltd registration complete and operational.
- ✋ Grievance Officer appointed.
- ✋ Razorpay live mode activated (KYC submitted and approved).
- ✋ AWS SES out of sandbox.
- ✋ MSG91 production DLT templates approved.
- ✋ GSTIN obtained.
- ✋ Privacy Policy, T&Cs, Cookie Policy reviewed by counsel and live.
- ✋ One full disaster recovery drill performed.
- ✋ Penetration test scheduled or completed.
- ✋ Backup restore validated end-to-end at least once.

## 12.3 v1 deliberate non-goals

These items are explicitly out of v1 scope. Each is technical debt by design — we made a conscious tradeoff for time-to-market.

| ID | Non-goal | Why deferred | When to revisit |
|----|----------|--------------|-----------------|
| OUT-01 | Direct e-visa API integrations | Most countries don't expose APIs; architecture supports them via adapter pattern | When a high-volume country (Turkey, UAE, Sri Lanka) becomes feasible |
| OUT-02 | External partner logins | Internal team relays in v1; schema reserved | When ops bottleneck makes it painful |
| OUT-03 | Real-time WebSocket notifications | Polling at 30s for unread count is fine | When notification volume justifies push |
| OUT-04 | Self-serve refund flow | All refunds admin-initiated | When operational volume on refunds becomes painful |
| OUT-05 | SLA alerting | State history captured, alerting deferred | After 3 months of data accumulated for baseline thresholds |
| OUT-06 | PDF download of application form | Preview only via server-rendered HTML | When users actually ask for it |
| OUT-07 | Device fingerprinting | Razorpay + rate limiting cover v1 | If fraud appears |
| OUT-08 | Velocity-based fraud rules | Same as above | If fraud appears |
| OUT-09 | Multi-currency support | INR only for India-first launch | International expansion |
| OUT-10 | Cross-region S3 replication | Single Mumbai region | When DR posture needs to tighten |
| OUT-11 | PITR on Postgres | Daily snapshots only (cost) | When RPO needs to tighten |
| OUT-12 | Automated secrets rotation | Manual rotation v1 | When team / risk grows |
| OUT-13 | 2FA for end users | Admin-only 2FA | When abuse becomes visible |
| OUT-14 | VPN/IP allowlist for admin | TOTP-protected open access | When team grows beyond 20 staff |
| OUT-15 | Self-hosted observability | CloudWatch + Sentry SaaS | When SaaS cost becomes pain |
| OUT-16 | Mobile apps | Responsive web only | Validate web product first |
| OUT-17 | Multi-tenant Business accounts (multi-user) | Single user per Business v1 | When Business volume justifies |
| OUT-18 | Embassy-API status polling | Manual status updates by workers | With first direct integration |
| OUT-19 | Internationalisation (i18n) | English-only UI in v1; Hindi later | Plan during expansion |
| OUT-20 | Webhook subscriptions for users | No "notify my system" feature in v1 | Business demand |
| OUT-21 | Public API for partners | Internal API only | After product is stable |
| OUT-22 | Right to nominate (DPDP) | Awaiting DPDP Rules clarification | When rules finalised |
| OUT-23 | Hardware security keys for staff | TOTP in v1 | When team / risk grows |
| OUT-24 | Database-level state machine validation trigger | Application-layer only in v1 | When matrix stabilises |
| OUT-25 | Live chat support | Email-only support in v1 | When support volume justifies |
| OUT-26 | WhatsApp Business notifications | SMS + email only in v1 | Demand-driven |

## 12.4 v2 roadmap (indicative, not committed)

Buckets, with rough sequencing if v1 launches successfully.

### Bucket A — operational maturity (months 1–3 post-launch)
- Migrate from single EC2 to ECS Fargate.
- Enable PITR on Postgres.
- Cross-region S3 replication.
- SLA alerting layer.
- Self-serve refund (limited cases).
- Status page integration with auto-incident creation.
- WhatsApp Business notifications.

### Bucket B — fraud and security (months 3–6)
- Device fingerprinting.
- Velocity rules.
- VPN/IP allowlist for admin.
- WebAuthn replacing TOTP.
- Automated secrets rotation.
- Annual pentest cadence.

### Bucket C — embassy integrations (months 4–12)
- First direct integration: Turkey or Sri Lanka e-visa.
- Adapter framework hardening.
- Partner portal: external consultants get their own logins.
- Embassy status polling automated.
- Audit log for cross-border data flows per consent.

### Bucket D — product expansion (months 6+)
- Mobile apps (iOS, Android).
- Hindi UI.
- Multi-tenant Business accounts.
- Public API for partners (B2B).
- Travel package bundling.
- More countries, more visa types.

### Bucket E — compliance evolution
- Adapt to final DPDP Rules as they're notified.
- Right to nominate implementation.
- Annual privacy impact assessment.
- Data Protection Officer designation (if scale crosses Significant Data Fiduciary threshold).

## 12.5 Known limitations and risks

Operational and design risks to track post-launch.

### Single-region risk
- **Risk**: ap-south-1 outage → full service down.
- **Probability**: low but non-zero (AWS has had multi-hour regional outages).
- **Mitigation v1**: documented manual recovery to ap-southeast-1 from snapshots; 24+ hour RTO.
- **Mitigation v2**: cross-region replication of S3 and RDS read replica.

### Single point of failure during launch (EC2 host)
- **Risk**: host dies → service down until re-launch.
- **Probability**: medium over months.
- **Mitigation**: automated AMI; recovery ~15 min; migrate to Fargate per §8.12 trigger conditions.

### ClamAV signature gaps
- **Risk**: zero-day malware in uploaded documents.
- **Probability**: very low for an Indian B2C visa portal.
- **Mitigation**: ClamAV signature-based + manual document review by workers. v2: evaluate VirusTotal API or GuardDuty Malware Protection.

### Razorpay vendor lock
- **Risk**: Razorpay outage or policy change.
- **Probability**: low.
- **Mitigation**: adapter pattern in code allows swap to Stripe-India or Cashfree with limited code change. Test the alternative once a year.

### Field-level encryption key loss
- **Risk**: KMS key deletion or access loss → encrypted data unrecoverable.
- **Probability**: very low (KMS has 30-day deletion window, audit logs, IAM controls).
- **Mitigation**: KMS deletion disabled in production; access via IAM role only; periodic restore test.

### DPDP Rules not yet finalised
- **Risk**: when full rules are notified (later 2026 likely), specific operational requirements may differ from our v1 implementation.
- **Mitigation**: design is conservative — consent capture, retention, audit, encryption all exceed current explicit requirements. Adapt as rules finalise.

### Single-developer dependency
- **Risk**: at v1 launch the operational knowledge sits with one person.
- **Mitigation**: this specification document. Plus runbooks, ADRs, and onboarding docs as v1 launches.

## 12.6 Open technical questions for v2 design

These don't block v1 but are worth thinking about as v2 approaches:

- How do we structure multi-tenant Business accounts without sharding?
- What's the right testing pyramid for state-machine logic (right now we lean heavy on integration tests)?
- How do we approach feature flags (LaunchDarkly, OpenFeature self-hosted, simple env var)?
- Do we centralise notifications behind a single "notification platform" abstraction or keep dispatch logic in each domain?
- When do we extract `auth`, `notification`, `payment` into separate services? Trigger criteria?

## 12.7 Things this spec does not cover (yet)

Honest list of areas where the spec is light, intentionally:

- **Frontend specification** — completely out of scope here; written separately.
- **Detailed Terraform module code** — referenced but not embedded; lives in infra repo.
- **Exact UI copy for emails and SMS** — drafted with marketing/legal; templates defined.
- **Mobile app architecture** — v2.
- **Pricing model rationale** (how much to charge users) — business decision.
- **SEO and content strategy** — marketing concern.

These will get their own documents as they become relevant. Tracking issue or RFC suggested when each becomes timely.

## 12.8 How to extend this specification

When adding to or modifying this spec:

1. Open an RFC under `/docs/adr/` for significant decisions.
2. Update the relevant section(s) of this spec; never amend code-first.
3. Bump version in the index change log.
4. Communicate the change in the agreed channel.

When introducing a feature that touches multiple sections (e.g., a new entity affects domain model, data model, state machine, API, and security):

- Update all affected sections in one PR.
- Cross-reference between sections so navigation is preserved.
- If a section grows past ~30 pages, consider splitting it into a sub-section file with its own number suffix (e.g., `09a-encryption.md`).

## 12.9 Closing note

This document represents the consolidated thinking from five rounds of structured requirements gathering, with deliberate pushback against vendor proposal patterns where they didn't fit the actual product. Every architectural choice is rationally defensible and documented.

It is, however, only as useful as it is current. The single biggest risk to its value is drift: code changing without spec updates. Treat the spec as a first-class artifact, not a one-time deliverable.

For questions on any section, the right escalation path is:

1. Re-read the relevant section carefully — most things are answered if read in full.
2. Check ADRs for design rationale.
3. Ask the spec author or current tech lead.
4. If the answer requires a change to the spec, open an RFC.

Good luck building it.
