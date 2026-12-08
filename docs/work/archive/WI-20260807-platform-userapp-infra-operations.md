# WI-20260807-platform-userapp-infra-operations

**Status:** Archived 2026-12-07 (main `43562c3`): ownership claim released; its SuperAdmin and User App surfaces are on `main`.
Owner: Anubhab Dey
Collaborators: None
Started: 2026-08-07
Last updated: 2026-08-13

Development-plan reference:

- `docs/DEVELOPMENT_PLAN.md` — Superadmin control plane and customer app
  experience work

Detailed-plan reference:

- `docs/plans/superadmin-control-plane.md`
- `docs/plans/customer-app-experience.md`
- `docs/plans/customer-authentication.md`

Issue/PR reference: None

## Outcome

Anubhab Dey owns the active SuperAdmin and User App backend work, the shared
mail, notification, and authentication infrastructure those surfaces use, and
the related development server hosting, PostgreSQL setup, and DNS operations.
He also owns the HAL-to-CMS and CMS-to-HAL communication changes. Each
respective CMS surface owner owns the reception and handling of messages at
their CMS surface.

## Scope

- Platform SuperAdmin backend and its control-plane contracts
- User App backend and customer-facing HTTP contracts
- Shared authentication, mail outbox/SMTP delivery, and notification behavior
- HAL-to-CMS and CMS-to-HAL service communication contracts and delivery flows
- Development hosting, service configuration, database setup/migrations, and
  DNS work required for those backend surfaces

### Active coordination note (2026-08-11)

Codex is repairing the SuperAdmin administrator-list GORM base-model defect in
`src/superadmin/service.go` and adding focused SQL-shape plus disposable
PostgreSQL regression coverage. This is an internal query correction only: it
does not change the HTTP contract, authorization, schema, migrations, or any
other claimed surface.

Codex is adding a compact authenticated User App charger-location list under
`src/customerauth/`, its route, OpenAPI, and frontend contract. It must reuse
the full charger-list filters and published-hub/current-CPO boundary while
returning only charger name and attached-hub coordinates. No migration or
deployment is included.

Codex is completing the CMS-only User App charging-history slice under
`src/customerauth/`, its scoped list/detail projections, durable operational
event correlation, OpenAPI, and canonical User App handoff. It must not touch
HAL, add a migration, deploy, or claim physical charging acceptance.

Codex is also hardening the existing User App charging-start admission path in
`src/customerauth/`, OpenAPI, and the canonical User App handoff. A new start
must require the CMS live projection to be `AVAILABLE` and `FRESH`, preserve
same-customer active-intent replay, and serialize the final decision with a
connector-row lock. It must not add a route, migration, HAL/OCPP change,
deployment, or physical-charger claim.

Codex is correcting the platform worker current-status projection under
`src/platformops/`, its migration, SuperAdmin worker contract, and focused
regression coverage. Durable process history remains retained, but a restart
must supersede rather than duplicate the single current logical-worker entry.

The user-authorized tariff-targeting correction was implemented and deployed
under
`../archive/WI-20260813-tariff-targeting-visibility-sweep.md`. It shares the User App
price/start and publication boundaries, preserves session ownership, and does
not alter HAL/OCPP behavior.

## Non-goals

- This record does not authorize a production deployment, DNS change, database
  mutation, credential disclosure, or external-provider change by itself.
- It does not make Anubhab the owner of the HAL's internal OCPP connections,
  protocol state, transaction identifiers, or raw meter communication.
- CMS-side receipt, validation, domain handling, and persistence remain owned
  by the respective CMS surface owner; the communication owner must coordinate
  changes through the authoritative integration contract.

## Claimed surfaces

- `src/auth/`, `src/customerauth/`, `src/mail/`, and notification-related code
- Platform routes, handlers, OpenAPI, and SuperAdmin integration contracts
- User App routes, handlers, OpenAPI, and User App integration contracts
- CMS/HAL authenticated, idempotent service contracts and related integration
  documentation
- PostgreSQL migrations and environment/configuration needed by these surfaces
- `docs/guides/operations/`, relevant integrations, and deployment/DNS records

## Dependencies and blockers

None currently recorded.

## Contract impact

The User App published-charger projection now includes safe CPO-owned display,
category, use, and parking metadata. `CustomerHub.open_24_hours` is distinct
from `CustomerCharger.twenty_four_seven_open_status`; the latter is sourced
from the charger, and `hub_open_24_hours` identifies the attached hub value.
The projection continues to omit charger-host contact details, connection URLs,
sanctioned load, and HAL-owned state. Any concrete contract change must be
recorded and updated in its canonical contract, OpenAPI or service contract,
consumer guidance, and verification in the same implementation slice. The
communication change owner and receiving CMS surface owner must agree on
message semantics, authentication, idempotency, error handling, and
verification before a change is completed.

## Data and migration impact

Potentially affects the CMS PostgreSQL database, migrations, and deployment
configuration. Database and hosting actions require their own scoped review and
verification before execution.

## Current state

The worker-status correction adds migration 39 and an explicit
single-current-instance projection for each platform worker name. Historical
rows remain durable, while delayed heartbeats from superseded instances cannot
overwrite the replacement. It is deployed in revision `38625d9`; migrations 39
is applied and the service has one current row per logical worker.

The current shared development deployment is runtime source revision `38625d9`
with migrations through forty-four and 186 OpenAPI operations. The HAL runtime
GORM table mapping correction and User App charging-history release are active
without a database migration.

The ownership registration remains active. User App charger projections include
the CPO-owned display-safe `charger_name`, category/use, and parking metadata,
alongside safe hub fields and `connector_total_capacity`. Hub
`open_24_hours`, charger `twenty_four_seven_open_status`, and
`hub_open_24_hours` are separately represented. Charger-host contact details,
connection URLs, sanctioned load, and HAL-owned state remain excluded. The
Earlier deployment revision `3ca2c35` established the charging vertical,
nullable tariff metadata, tenant settings API, GST and hub state updates, compact
charger locations, and protected invoice-logo retrieval are active through
migration thirty-two
without a DNS or reverse-proxy change; the current deployment is revision
`0d50c09` as recorded above.

The isolated SuperAdmin administrator-list repair now binds GORM explicitly to
`models.PlatformAdmin` before joining `users`. Its SQL-shape regression test
passes, and a guarded disposable-PostgreSQL test covers execution, authority
filtering, projections, and keyset pagination when `TEST_DATABASE_URL` is set.

The local User App source now includes a compact map-marker projection for
published chargers: `charger_name`, attached-hub `latitude`, and attached-hub
`longitude` only. It shares the full charger list's optional filters, cursor
rules, near-me behavior, current-CPO scope, and customer-visible-hub boundary.

The current deployed source also adds CPO/customer-scoped materialized
charging-session history, frozen commercial/session detail, safe payment/debit
cross-links, and session-correlated charging SSE invalidations. The deployed
OpenAPI has 186 operations and also includes tenant-scoped CPO
charging-session list/detail reads.

The deployed source additionally contains the User App charging-start admission
hardening described above. It does not change the deployed revision's
186-operation OpenAPI count.

## Verification

- Focused User App charging history/projection tests and route/OpenAPI parity
  passed, alongside the PowerShell documentation verifier, serial full Go
  tests, serial vet, and `git diff --check`. Disposable PostgreSQL coverage
  stays skipped until `TEST_DATABASE_URL` is explicitly selected; physical
  charger acceptance remains deferred.

- Focused User App charging-start admission tests, route/OpenAPI parity, the
  PowerShell documentation verifier, serial full Go tests, serial vet, and
  `git diff --check` passed. The guarded PostgreSQL lifecycle regression is
  skipped because `TEST_DATABASE_URL` is not selected; physical charger and
  real CMS-to-HAL-to-charger acceptance remain unverified by design.

- `go test ./src/customerauth -count=1` passed for the compact map-marker
  projection, including serialized exact-field coverage.
- `./scripts/verify-docs.ps1` passed with the OpenAPI count updated to 158.
- The focused route/OpenAPI Go test is currently unverified on this workstation:
  an unrestricted run exhausted available Go runtime memory, and bounded
  single-process retries exceeded two minutes while compiling. No migration,
  deployment, or database action was attempted.
- The database-free User App projection test now proves serialized hub and
  charger opening-hour values remain separate when they differ.
- `go test ./src/customerauth -count=1` and OpenAPI/runtime route-contract
  verification passed for the split.
- `go test ./...`, `go vet ./...`, the opening-hour residue scan, and
  `git diff --check` passed for the split.
- The database-free User App projection test now covers the propagated
  charger, hub, and connector-capacity fields while retaining `UNKNOWN` live
  availability.
- `go test ./src/customerauth -count=1`, OpenAPI/runtime route-contract
  verification, `go test ./...`, `go vet ./...`, and `git diff --check`
  passed.
- OpenAPI/runtime route-contract verification passed.
- `go test ./...` passed.
- `go vet ./...` passed.
- `git diff --check` passed.
- Earlier revision `3ca2c35` was active under `evcmsnew-dev.service`; the live OpenAPI
  exposes 162 operations and migration thirty-two is applied. Loopback/public
  liveness and readiness, Swagger, raw OpenAPI, and the protected
  `/api/v1/app/chargers/locations` 401 boundary passed. The post-rehost journal
  has no error, panic, or fatal records.
- The later shared deployment is revision `3f3a952`: migration thirty-three is
  applied and the current live OpenAPI surface has 172 operations. Service,
  public/loopback health, Swagger, and raw OpenAPI remain healthy.
- Revision `2e8fdb3` is now active after migration thirty-four; the live
  service remains healthy with 172 OpenAPI operations.
- Earlier revision `e831b32` was active after migration thirty-five; the live service
  remains healthy with 176 OpenAPI operations.
- Earlier revision `0d50c09` was active; the service was enabled with zero
  restarts, loopback/public health and readiness, Swagger, raw OpenAPI, and the
  post-rehost journal scan passed.
- Earlier revision `87b8727` was active with the 177-operation contract; the service
  is enabled with zero restarts, loopback/public health and readiness, Swagger,
  raw OpenAPI, the unauthenticated history-route boundary, and the post-rehost
  journal scan passed.
- Merge revision `4377383` is now active with the 177-operation contract; the
  service is enabled with zero restarts, loopback/public health and readiness,
  Swagger, raw OpenAPI, GST route boundaries, and the post-rehost journal scan
  passed.
- Revision `172bcd4` is now active with the 177-operation contract; the service
  is enabled with zero restarts, loopback/public health and readiness, Swagger,
  raw OpenAPI, the unauthenticated charging-start boundary, and the post-
  rehost journal scan passed.
- Earlier revision `d368903` deployment evidence established the prior
  161-operation contract, tenant settings/GST/CMS-HAL routes, and connector
  projection behavior before the current release.
- The protected User App charger route returned `401` without credentials.
- The current release is active on the loopback listener and public health and
  Swagger routes passed; the live OpenAPI contains 161 operations.
- The User App documentation remains aligned with its FE handoff and OpenAPI
  `connector_total_capacity` field.
- The PowerShell documentation verifier was not run because `pwsh` is
  unavailable on this Ubuntu host.
- `go test ./src/superadmin -count=1`, `go test -p 1 ./...`, `go vet -p 1
  ./...`, and `git diff --check` passed for the administrator-list repair.
- The PostgreSQL execution regression test is present but skipped locally
  because `TEST_DATABASE_URL` is not configured; no database was selected or
  modified for this repair.

## Handoff

Anubhab Dey is the active owner. Other contributors should consult this item
before changing a claimed responsibility and record any genuine overlap here.

## Completion

Not complete. Move this item to `docs/work/archive/` after the ownership scope
is released or superseded, with final outcome and verification recorded.
