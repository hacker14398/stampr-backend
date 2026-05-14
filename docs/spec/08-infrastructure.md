# 08 — Infrastructure & Deployment Topology

Two topologies are documented: the **launch topology** (cost-optimised, single EC2) and the **target topology** (ECS Fargate, the migration end-state). The application is built from day 1 to deploy to either without code changes — only configuration and infra differ.

## 8.1 AWS account and region strategy

- **Single AWS account** for v1. Multi-account (Organizations) is v3+.
- **Region**: ap-south-1 (Mumbai) for all production resources. Data residency mandated by DPDP Act for Indian Data Principals.
- **Secondary region** (ap-southeast-1, Singapore) reserved for future cross-region S3 replication; not provisioned in v1.

## 8.2 Network topology

VPC layout for both launch and target topologies:

```
VPC (10.0.0.0/16) — ap-south-1
├── Public subnets   (10.0.1.0/24, 10.0.2.0/24)   — 2 AZs
│   ├── NAT Gateway (one per AZ in target topology; single in launch)
│   ├── Application Load Balancer (target topology only)
│   └── (Launch: EC2 instance with EIP)
│
├── Private app subnets (10.0.11.0/24, 10.0.12.0/24)
│   └── (Target: Fargate tasks)
│
└── Private data subnets (10.0.21.0/24, 10.0.22.0/24)
    ├── RDS Postgres (Multi-AZ in target, single-AZ in launch)
    └── ElastiCache Redis
```

VPC endpoints (gateway + interface) for S3, KMS, Secrets Manager, ECR — avoids NAT traffic costs for AWS-internal calls.

Security groups:
- **alb-sg** (target): ingress 80/443 from 0.0.0.0/0
- **app-sg**: ingress from alb-sg on app port; egress all
- **db-sg**: ingress 5432 from app-sg only
- **redis-sg**: ingress 6379 from app-sg only

## 8.3 Launch topology (single EC2)

Cost-optimised v1 shape. Target: < ₹15,000/month total infra.

```
                    Internet
                       │
                       ▼
              Route 53 (visa-portal.com,
                       admin.visa-portal.com,
                       api.visa-portal.com)
                       │
                       ▼
                  CloudFront
              (frontend + static-assets)
                       │
                       ▼
                  EC2 instance
          (t4g.small ARM, ap-south-1a)
          ┌────────────────────────────┐
          │  nginx (TLS termination)   │
          │  ↓                         │
          │  cmd/api  (systemd)        │
          │  cmd/worker (systemd)      │
          │  clamd (systemd)           │
          └────────────────────────────┘
                       │
       ┌───────────────┼───────────────┐
       ▼               ▼               ▼
    RDS Postgres   ElastiCache    S3 (3 buckets)
    db.t4g.small   cache.t4g.small  + KMS
    (single AZ)    (single node)
```

### EC2 sizing
- **t4g.small** (ARM Graviton, 2 vCPU, 2 GB RAM): ~₹1,500/month.
- 20 GB gp3 EBS root volume.
- IAM instance profile with permissions to:
  - Read from Secrets Manager
  - Read/write to the three S3 buckets
  - KMS Decrypt on document encryption key
  - Textract InvokeAnalyzeID
  - SES SendEmail / SendTemplatedEmail
  - CloudWatch Logs PutLogEvents and metrics PutMetricData
- User data script: install nginx, Docker (for clamd container), pull app image from ECR, register systemd units.

### nginx role
- TLS termination (ACM cert via Certbot for v1 since ALB is not used; in target topology ACM handles this at ALB).
- Reverse proxy to Go API on localhost:8080.
- Rate limiting at edge (additional layer over Redis-based rate limiting).
- Static error pages for 502/503/504.

### Systemd units

`/etc/systemd/system/visa-api.service`:
```ini
[Unit]
Description=Visa Portal API
After=network.target

[Service]
Type=simple
User=app
EnvironmentFile=/etc/visa-portal/env
ExecStart=/opt/visa-portal/api
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
```

Equivalent for `visa-worker.service` and `clamd.service` (the latter typically packaged with ClamAV).

### RDS Postgres (launch)
- `db.t4g.small` (2 vCPU, 2 GB RAM), 20 GB gp3 storage, Postgres 16.
- Single-AZ (cost). Daily automated snapshot, 7-day retention.
- Performance Insights disabled (cost). Slow query log enabled.
- Encryption at rest with default KMS key.
- Backup window 19:00–20:00 IST (off-hours).
- Maintenance window Sun 03:00–04:00 IST.
- Estimated cost: ~₹2,800/month.

### ElastiCache Redis (launch)
- `cache.t4g.small` single-node, Redis 7.
- AOF persistence enabled (Asynq durability).
- TLS in transit enabled.
- AUTH password from Secrets Manager.
- No automatic snapshots in v1 (Redis content can be reconstructed; jobs can be re-enqueued from DB state if needed).
- Estimated cost: ~₹2,500/month.

### Single-EC2 limitations to plan around
- **Single point of failure**: one EC2 dies → service down. Acceptable risk for v1 launch (recovery via re-launch from AMI in ~10 minutes), but the migration to Fargate must happen before traffic warrants 99.9%+ availability commitments.
- **Deploy downtime**: rolling-deploy not possible. Deploys cause ~10 second downtime as systemd restart cycles. Use blue-green at the DNS level for zero-downtime if needed: spin up new EC2 with new version, switch Route 53 record, tear down old.
- **Resource contention**: api, worker, clamd all on one box. Heavy OCR jobs could starve API requests. Monitor CPU/memory and migrate to Fargate when contention is observed.

### Backup of EC2
- AMI snapshot weekly via AWS Backup.
- Application state lives in RDS and S3 — EC2 is stateless and reproducible from Terraform.

## 8.4 Target topology (ECS Fargate)

Migration target. Triggered by any of: (a) traffic justifies it, (b) deploy downtime becomes operationally painful, (c) team adds >3 developers.

```
                    Internet
                       │
                       ▼
              Route 53 (split, as above)
                       │
                       ▼
                  CloudFront ──► S3 (static-assets)
                       │
                       ▼
              Application Load Balancer
              (HTTPS, ACM cert, ap-south-1a + 1b)
                       │
                       ▼
          ┌────────────┴────────────┐
          ▼                         ▼
     ECS Fargate                 ECS Fargate
     Service: api                Service: worker
     (2+ tasks)                  (1+ tasks)
     │                           │
     │ Sidecars per task:        │ Sidecars per task:
     │ - clamd                   │ - clamd
     │                           │
     └────────────┬──────────────┘
                  ▼
       ┌──────────┴──────────┐
       ▼                     ▼
    RDS Postgres        ElastiCache Redis
    Multi-AZ            Multi-AZ (cluster mode)
```

### ECS specifics
- **Cluster**: one ECS cluster, Fargate launch type.
- **Service: api**: 2 tasks min, auto-scale 2–6 based on CPU/request count. Task definition: 1 vCPU / 2 GB. clamd sidecar: 0.5 vCPU / 1.5 GB.
- **Service: worker**: 1 task min, auto-scale 1–3 based on queue depth. Same task definition shape.
- **Task IAM role**: same permissions as launch EC2 instance profile.
- **Networking**: tasks in private app subnets, ALB in public subnets.
- **Service discovery**: internal API not needed (single-service topology).

### ALB configuration
- Two listeners: 80 (redirect to 443), 443 (terminate TLS).
- Target groups:
  - `api-tg` → port 8080, health check `/healthz`, 5s interval.
  - One target group sufficient — admin and user APIs share the same app, routing via host header in app code.
- WAF: AWS Managed Rules common ruleset + bot control. Rate limit at WAF level for additional defense.

### RDS Postgres (target)
- `db.t4g.medium` Multi-AZ.
- 100 GB gp3.
- 7-day automated backup + manual snapshot pre-deploy.
- Consider PITR enable if SLAs tighten.
- Estimated cost: ~₹10,000/month.

### ElastiCache Redis (target)
- `cache.t4g.medium` Multi-AZ with replica.
- TLS, AUTH, AOF persistence.
- Automated snapshots daily.
- Estimated cost: ~₹6,000/month.

## 8.5 DNS and TLS

### Route 53 hosted zone
- `example.com` (placeholder; actual domain TBD).
- Records:
  - `example.com` → CloudFront (frontend SPA hosting).
  - `www.example.com` → CloudFront.
  - `api.example.com` → ALB (target) / EIP (launch).
  - `admin.example.com` → CloudFront serving admin SPA, ALB for admin API.
  - `mail.example.com` MX records → SES.
  - SPF, DKIM (3 records), DMARC TXT records.
  - CAA records restricting cert issuance to Amazon CAs.

### ACM certificates
- Wildcard cert `*.example.com` plus apex `example.com` issued in us-east-1 (for CloudFront) and ap-south-1 (for ALB).
- Auto-renewal via ACM (requires DNS validation records permanent in Route 53).

### TLS configuration
- TLS 1.2 minimum, TLS 1.3 preferred.
- Modern cipher suites only (ALB security policy `ELBSecurityPolicy-TLS13-1-2-2021-06`).
- HSTS header with 1-year max-age (applied by app middleware).

## 8.6 Environment strategy

Three environments. All in ap-south-1.

### local
- Per-developer, on developer's machine.
- `docker-compose.yml` with services: postgres:16, redis:7, localstack (S3 mock), maildev (email mock), clamav, asynq-web.
- Frontend served via Vite dev server, talks to local API.
- Razorpay test mode but with real test keys (sandbox emails/SMS not used here; mocked).

### staging
- Mirror of production at smaller size.
- t4g.small EC2 (same as launch prod) or 1 Fargate task each (target).
- Separate RDS instance (db.t4g.small), separate Redis.
- Separate S3 buckets (`*-staging`).
- **Real test-mode integrations**: Razorpay test mode, MSG91 sandbox, SES sandbox (verified email addresses for testing).
- Accessible at `staging.example.com` / `staging-api.example.com` / `staging-admin.example.com`.
- Basic-auth at nginx/ALB layer to discourage random access during pre-launch.

### production
- Full prod topology per launch or target shape.
- All real integrations live.
- Accessible at apex domain.

## 8.7 Configuration management

### Configuration sources (in load priority order)
1. Environment variables (always overrides).
2. AWS Secrets Manager (loaded at startup into in-memory config).
3. Defaults baked into binary.

### Config struct (Go)
```go
type Config struct {
    Env                string  // local | staging | production
    AppHost            string  // e.g., :8080
    DatabaseURL        string  // from Secrets Manager
    RedisURL           string  // from Secrets Manager
    RazorpayKeyID      string
    RazorpayKeySecret  string
    RazorpayWebhookSecret string
    MSG91AuthKey       string
    SESFromAddress     string
    S3UploadsRawBucket string
    S3UploadsCleanBucket string
    S3StaticBucket     string
    KMSKeyAlias        string
    SentryDSN          string
    SessionSigningKey  string
    AdminSessionSigningKey string
    LogLevel           string
}
```

Loaded once at startup. Fail fast if any required value is missing — refuse to start.

### Per-environment differences
- Database URLs, Redis URLs, S3 bucket names: environment-specific suffix.
- Razorpay keys: test vs live.
- MSG91: sandbox vs production.
- Log level: `debug` local, `info` staging, `info` prod with sampling for verbose paths.
- Sentry environment tag.

## 8.8 Infrastructure as Code

### Tooling
- **Terraform** for AWS resources. Single repo (`visa-portal-infra`), Terraform Cloud for state and runs.
- **Module structure**:
  ```
  /modules/
    network/    — VPC, subnets, NAT, SGs
    rds/        — Postgres
    redis/      — ElastiCache
    s3/         — Three buckets, KMS keys
    compute-ec2/   — Launch topology
    compute-fargate/  — Target topology
    cloudfront/ — Frontend distribution
    route53/    — DNS records
    iam/        — Roles and policies
    monitoring/ — CloudWatch alarms, log groups
  /envs/
    staging/main.tf
    production/main.tf
  ```

- **State**: separate state per environment, never shared.

### Bootstrap steps
1. Create AWS account, set up MFA on root, create IAM admin user.
2. Set up Terraform Cloud workspace per env, store AWS keys as workspace variables.
3. `terraform apply` on the network module first.
4. Then RDS, Redis, S3 in parallel.
5. Then compute.
6. Then CloudFront and DNS.

### Drift management
- No manual changes to production infra. All changes via Terraform PR.
- Drift detection runs weekly via Terraform Cloud.
- Emergency manual changes documented in a `manual-changes.md` and reconciled into Terraform within 48 hours.

## 8.9 Deployment frequency and risk model

| Environment | Frequency | Risk | Approval |
|-------------|-----------|------|----------|
| local | Continuous | None | None |
| staging | Per merge to `main` | Low | Automated |
| production | Per tagged release | Medium | Manual (one engineer + product) |

Hot-fix path: from `main` directly to prod with same tag/approval, no need to branch.

## 8.10 Cost projection (launch)

Rough monthly estimates in INR, ap-south-1 prices.

| Item | Estimate |
|------|----------|
| EC2 t4g.small (730h) | ₹1,500 |
| EBS 20 GB gp3 | ₹200 |
| RDS db.t4g.small | ₹2,800 |
| RDS storage 20 GB | ₹250 |
| RDS backup storage (free up to DB size) | ₹0 |
| ElastiCache cache.t4g.small | ₹2,500 |
| S3 (10 GB total across buckets) | ₹200 |
| S3 requests | ₹100 |
| KMS (one CMK + ~10k requests) | ₹100 |
| CloudFront (50 GB egress) | ₹400 |
| Route 53 (one hosted zone, low queries) | ₹100 |
| Data transfer out (EC2, conservative) | ₹500 |
| Textract (1k passport scans) | ₹500 |
| SES (10k transactional emails) | ₹100 |
| Sentry (free tier covers v1) | ₹0 |
| **Total** | **~₹9,200** |

MSG91 SMS pricing separate (~₹0.15–0.20 per SMS in India), Razorpay fees 2% of transaction volume — both are revenue-coupled, not fixed.

Target topology adds ~₹10,000/month over launch (ALB, Fargate, RDS upgrade, Redis upgrade).

## 8.11 Disaster recovery

### RTO 8h / RPO 24h (v1 targets)

Scenarios and recovery procedures:

**EC2 host failure (launch topology)**
- Detection: CloudWatch alarm on instance status check fail.
- Recovery: re-launch from latest AMI via Terraform (`terraform apply` on the compute module recreates the instance). User data script pulls latest container image and starts services.
- Estimated recovery time: 15 minutes.

**RDS instance failure**
- Detection: RDS event subscription + CloudWatch alarm.
- Single-AZ launch: restore from latest snapshot. Up to 24h data loss in worst case (RPO).
- Multi-AZ target: automatic failover, ~60s downtime.

**Region failure (ap-south-1 outage)**
- Out of scope for v1 — cross-region replication not in place.
- Manual recovery from S3 cross-region snapshots (taken weekly via Backup) and RDS snapshot shipped to ap-southeast-1.
- Estimated recovery time: 24+ hours.

### DR drill cadence
- Pre-launch: do one full DR exercise (simulate EC2 loss, restore from AMI, verify functionality).
- Post-launch: quarterly.

## 8.12 Migration checklist: launch → Fargate

Triggered by ops pain or growth. The migration is mechanical because the app is already containerised.

1. Build and push production image to ECR (already done as part of launch CI/CD).
2. Apply Fargate Terraform module to staging. Validate.
3. DNS: create a parallel `api-fargate.example.com` pointing to ALB. Run smoke tests.
4. Cut DNS over with a 60-second TTL change: `api.example.com` → ALB.
5. Drain and terminate EC2 after 24 hours of clean Fargate operation.

No application code changes. No data migration. Database and Redis are untouched.
