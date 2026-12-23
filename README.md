# EV CMS Backend

Multi-tenant Go CMS for CPO organizations. It manages the commercial and
administrative side of an EV charging network. The separate Go HAL remains
responsible for OCPP protocol behavior.

It covers platform administration, CPO administration and network setup,
customer apps (accounts, wallet, charging, invoices, ratings, support), charging
through the HAL, and the optional Charging on Wheels (CoW) module.
`docs/DEVELOPMENT_PLAN.md` lists what exists today and what comes next. See
`docs/AUTHENTICATION.md` for the API and configuration contract,
`docs/CPO_ADMINISTRATION.md` for platform CPO provisioning and app identity,
`docs/guides/workflows/frontend-integration.md` for client integration rules,
`docs/guides/concepts/backend-engineering-rules.md` for backend engineering rules, and
`docs/DEVELOPMENT_PLAN.md` for current state and sequencing.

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
CoW is a default-off per-CPO module grant, not a platform-subscription
entitlement (see the CoW section below). The Superadmin CPO surface also provides collection search/filter/cursors,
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

The initial superadmin email, independent authentication and
encryption keys, and SMTP settings are required by the credential surface.
`MAIL_ENABLED=true` is required for administrative login, password recovery and
the first superadmin's temporary password, which is sent by email.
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
before idempotently bootstrapping the configured initial superadmin and, when
`HOME_CPO_SEED_ENABLED=true`, the platform owner's own company, and serving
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
Client integration rules for every frontend are in
`docs/guides/workflows/frontend-integration.md`.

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

`scripts/test-local-postgres.ps1` creates throwaway PostgreSQL 19 and 17
clusters and runs the checks against both (`-Packages` narrows the run). CI
(`.github/workflows/ci.yml`) runs build, vet, docs, migration and PG19/PG17
tests on every push to `main`, `anubhab-work` and the CPO API branch.

## CoW (Charging on Wheels)

A CPO that has the CoW grant runs mobile charging Units (a van, a mobile charger
and a battery) driven by its own Drivers. Everything below is on `main` and live
on VPS2; `docs/README.md` maps each surface to its contract.

- **Drivers** have their own CPO-scoped login under `/api/v1/driver`, apply with
  documents (DL plus EPIC or Aadhaar; PAN optional; stored encrypted with
  `DRIVER_DOCUMENT_*` settings; Platform SuperAdmin never sees them), are
  approved onto the roster, and go on duty. Shifts end automatically at the
  CPO's max continuous duty (default 8 hours) through the required
  `cow-duty-limit` worker.
- **Van booking (ROAMING, being built):** a customer lists the vans that can
  come to their car with their prices and sends a request to one van or to
  several at once; the first Driver to accept gets it (`src/roaming`, required
  worker `roaming-booking-due`). Setting off, arrival, charging under a
  booking and the close are not built yet.
- **Fleet:** circle Zones with their own GST profile, vans and Units. A charger
  put in a Unit becomes `MOBILE` and hubless. Chargers carry a usage scope
  (`ANY`, `HUB_ONLY`, `COW_ONLY`).
- **Position and battery** readings come from CPO staff (`MANUAL_OPERATOR`) or
  the assigned Driver on duty (`DRIVER_APP`), with 30-minute staleness and 20%
  low-battery flags.
- **Pricing:** each Zone is priced per mode (FIXED, ROAMING) with versioned
  sheets, group overrides and, for ROAMING, visit fees and distance slabs plus
  a Roaming policy. A mode is enabled in a Zone only with a price in force.
- **Charging:** customers check `GET /api/v1/app/cow/availability`; FIXED-mode
  charging uses the normal start route and needs an ACTIVE Driver on duty and a
  fresh Unit position inside its Zone. ROAMING bookings are not built yet.
- **Commercial add-on records** (Platform-only) do not enable CoW, attest
  payment or change access.

CPO staff routes are written by the CPO API developer from each slice's
contract; Driver and customer routes are built in the main line.
