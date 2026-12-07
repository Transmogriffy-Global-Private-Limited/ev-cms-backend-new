# EV CMS Backend

Multi-tenant Go CMS for CPO organizations. It manages the commercial and
administrative side of an EV charging network. The separate Go HAL remains
responsible for OCPP protocol behavior.

The current implementation includes the tenancy/schema foundation and the
administrative authentication and credential boundary. See
`docs/AUTHENTICATION.md` for the API and configuration contract,
`docs/CPO_ADMINISTRATION.md` for platform CPO provisioning and app identity,
`docs/SUPERADMIN_FRONTEND_HANDOFF.md` for the complete SuperAdmin frontend
integration handoff,
`docs/guides/concepts/backend-engineering-rules.md` for backend engineering rules, and
`docs/DEVELOPMENT_PLAN.md` for approved sequencing.

CPO access is granted or removed manually by platform superadmins through
activation and suspension. Platform superadmins also manually manage
subscription plans and CPO subscription periods/statuses; this does not change
CPO access automatically. Platform-subscription feature-key overrides are not defined.
There is no **platform-subscription** payment provider, platform invoice,
platform-payment checkout, or platform-payment webhook. Subscription payment
collection and confirmation are external/manual; the present issue/renew API
records a reason and actor but has no structured payment-proof fields.
An automatic subscription **lifecycle worker** does run: it queues expiry
warnings and marks elapsed periods EXPIRED. It does not collect payments,
automatically renew a plan, or activate/suspend the CPO.
CoW separately provides default-off per-CPO module grants and signed-in CPO discovery, plus customer-owned saved service addresses. These are not platform-subscription entitlements. See `docs/contracts/api/cow-module-entitlement.md` and `docs/contracts/api/cow-customer-service-addresses.md`; source commit `77d2d85885d2fa4db8559ccbeb7c8049a0d9f974` does not establish VPS2 deployment. The Superadmin CPO surface also provides collection search/filter/cursors,
business-profile maintenance, lifecycle decision evidence, primary-admin
recovery/onboarding status, and scoped CPO administrative-session revocation.

## Local requirements

- Go 1.25 or later
- PostgreSQL with a user that can create tables and indexes in the target
  database

## Configure

Copy `.env.example` to the ignored `.env` file and replace every required
placeholder. The service loads `.env` first and process environment variables
override its values.

```powershell
Copy-Item .env.example .env
```

The initial superadmin email and password, independent authentication and
encryption keys, and SMTP settings are required by the credential surface.
`MAIL_ENABLED=true` is required for administrative login and password recovery.
The checked-in example selects Hostinger implicit TLS on
`smtp.hostinger.com:465` with `team@transev.in`; supply only the mailbox
password in the ignored `.env` or process environment. Do not commit `.env` or
real credentials.

## Run

```powershell
go mod download
go run .
```

Startup connects to PostgreSQL and applies embedded versioned up migrations
before idempotently bootstrapping the configured initial superadmin and serving
requests. The code default remains `127.0.0.1:8080`; the current development
example opts into temporary unrestricted network access with:

```dotenv
HTTP_ADDR=0.0.0.0:8080
CORS_ALLOW_ALL=true
```

Other machines use `http://<server-ip>:8080`, not `http://0.0.0.0:8080`.
Authentication and tenant authorization remain enforced.

Health endpoints:

- `GET /health/live` reports process liveness.
- `GET /health/ready` checks PostgreSQL and every enabled required worker for
  this process; stale or missing workers keep the service out of readiness.

Authentication and tenant integration endpoints are documented in
`docs/AUTHENTICATION.md`. Platform CPO management is documented in
`docs/CPO_ADMINISTRATION.md`. Public CPO-scoped customer signup is documented
with the complete app-user login, session, `me`, and password surface in the
HTTP contract and OpenAPI explorer.

Interactive API documentation is served from the same listener:

- `http://<server-ip>:8080/docs/` — embedded Swagger UI with **Try it out**
- `http://<server-ip>:8080/openapi.yaml` — canonical OpenAPI 3.1 contract

Both routes are registered only when `API_DOCS_ENABLED=true` (the backward-
compatible default and current development setting). Set it to `false` in
sensitive deployments; restart is required.

Every request that reaches Gin emits one safe JSON completion record to stdout
and returns a server-generated `X-Request-ID`. Logs contain method, matched
route template, status, latency, response size, safe authenticated identifiers,
and handled API error code; they never contain bodies, raw paths, queries,
credentials, tokens, OTPs, email, user agents, app IDs, or API messages. See
`docs/contracts/internal/http-request-logging.md` for the exact schema and
proxy behavior. Recovered panics add a correlated JSON stack diagnostic without
Gin's raw request dump or the recovered value.

`LOG_LEVEL=INFO` is the concise default. Set `LOG_LEVEL=DEBUG` and restart for
safe developer request-start and handled-error component/type diagnostics; the
same content and secret exclusions remain mandatory.

The complete human endpoint handoff is
`docs/contracts/api/administrative-http-api.md`.
The focused no-chat-history SuperAdmin frontend handoff is
`docs/SUPERADMIN_FRONTEND_HANDOFF.md`.

## Migrations

Run all pending up migrations:

```powershell
go run ./cmd/migrate -direction up
```

Roll back only the latest applied migration:

```powershell
go run ./cmd/migrate -direction down
```

Down migrations remove data. Inspect the selected database and migration before
running them. The application never runs a down migration automatically.

## Verify

```powershell
.\scripts\verify-docs.ps1
go test ./...
go vet ./...
```

PostgreSQL integration tests run only when `TEST_DATABASE_URL` names an
explicitly selected disposable database:

```powershell
$env:TEST_DATABASE_URL = 'postgres://postgres@127.0.0.1:5432/ev_cms_test?sslmode=disable'
go test ./src/auth ./src/cpo ./src/mail ./src/integrations -count=1
```

## CoW commercial C1 source candidate (2026-12-01)

A non-authorizing CoW commercial child add-on foundation is present in the source candidate. See `docs/contracts/api/cow-commercial-addon-foundation.md`. Its plan offerings and per-period subscription proposals do **not** enable CoW, attest payment or change CMS/CoW access. This paragraph documents source content, not a VPS deployment.

## CoW Driver login plane source candidate (2026-12-02)

CPO-scoped CoW Driver accounts and sessions under `/api/v1/driver` (signup, login with email OTP, refresh, sessions, logout, password recovery), gated on an ACTIVE CPO with the CoW grant enabled. See `docs/contracts/api/cow-driver-authentication.md`. It grants no duty, dispatch or charging authority. This paragraph documents source content, not a VPS deployment.

## CoW Driver applications source candidate (2026-12-02)

Driver application lifecycle: the Driver's own application under `/api/v1/driver/application` (fill in, submit, withdraw, history) and CPO staff review machinery in `src/driverapplication` (list, detail, start review, request changes, approve, reject; `cow.drivers.read/review`). CPO staff HTTP routes are owned by the CPO API team. See `docs/contracts/api/cow-driver-applications.md`. This paragraph documents source content, not a VPS deployment.

## CoW Driver documents source candidate (2026-12-02)

Driver application documents (DL plus EPIC or Aadhaar, PAN optional) under `/api/v1/driver/application/documents`, stored AES-256-GCM encrypted on local disk (`DRIVER_DOCUMENT_*` settings), with CPO staff list, download, verify and reject machinery in `src/driverapplication`. Aadhaar keeps only the last four digits. See `docs/contracts/api/cow-driver-applications.md`. This paragraph documents source content, not a VPS deployment.

## CoW Driver duty source candidate (2026-12-02)

Approving a Driver application now makes the Driver ACTIVE on the CPO's roster. Drivers start and end duty under `/api/v1/driver/work` and `/api/v1/driver/duty`; shifts end by themselves at the CPO's max continuous duty (default 8 hours) through the new required `cow-duty-limit` worker. CPO staff roster, suspend, reinstate, end-duty and duty policy machinery live in `src/driverduty`. See `docs/contracts/api/cow-driver-duty.md`. This paragraph documents source content, not a VPS deployment.

## CoW fleet and Zones source candidate (2026-12-03)

CoW Zones (center + radius circles with their own GST profile, versioned), service vehicles (vans) and Units (one van + one mobile charger + battery capacity, assignable to a Zone in FIXED or ROAMING mode) as CPO staff machinery in `src/cowfleet`. A charger put in a Unit becomes MOBILE and can no longer get a hub or be customer-visible. No new HTTP routes in this slice; the CPO API team adds them. See `docs/contracts/api/cow-fleet-zones.md`. This paragraph documents source content, not a VPS deployment.

## CoW Unit position and battery source candidate (2026-12-03)

CPO staff can type in each CoW Unit's position and battery level (source `MANUAL_OPERATOR`; the Driver app stream comes later and uses the same table). Every reading is kept; the CMS shows the latest position and battery per Unit with staleness (30 minutes), low battery (below 20%) and whether the Unit is inside its assigned Zone, plus a fleet board. CPO staff machinery in `src/cowfleet`; the CPO API team adds the 4 routes. See `docs/contracts/api/cow-unit-telemetry.md`. This paragraph documents source content, not a VPS deployment.

## CoW Driver-to-Unit assignment source candidate (2026-12-03)

CPO staff assign one Driver to one CoW Unit (one at a time on each side, history kept; retiring the Unit or suspending the Driver ends it). The Driver app shows the Driver's assigned Unit (`GET /api/v1/driver/unit`) and sends that Unit's position and battery while on duty (`POST /api/v1/driver/unit/telemetry`, source `DRIVER_APP`). Migration `000090`, 335 operations. CPO staff machinery in `src/cowfleet/assignments.go`; the CPO staff routes are written by the CPO API team from `docs/contracts/api/cow-unit-driver-assignment.md`.

## CoW Zone pricing and Roaming policy source candidate (2026-12-04)

CPO staff price each Zone per mode (FIXED and ROAMING) with versioned, schedulable price sheets: per-unit price (ROAMING per kWh only), customer-group overrides, and for ROAMING the visit fees and straight-line distance slabs. A CPO-wide Roaming policy (no-show wait, arrival geofence, safety buffer, visit-fee switches) with per-Zone overrides. A mode is enabled in a Zone only when it has a price in force (and, for ROAMING, a policy). Migration `000091`, OpenAPI unchanged (335). Machinery in `src/cowpricing`; the CPO staff routes are written by the CPO API team from `docs/contracts/api/cow-zone-pricing.md`.
