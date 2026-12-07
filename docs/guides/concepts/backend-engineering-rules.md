# Backend Engineering Rules

Standing rules for anyone (human or AI agent) changing this backend. `AGENTS.md`
is the operating contract; this guide holds the detailed rules and checklists
it points to. Exact field-level behaviour lives in
`docs/contracts/openapi/openapi.yaml` and
`docs/contracts/api/administrative-http-api.md`; when this guide and the code
disagree, inspect the code and fix whichever is wrong.

## Tenancy and Identity Model

- A CPO is a tenant organization, not a global user role.
- `users` are global administrative login identities for platform and CPO staff.
- `platform_admins` grants platform SuperAdmin authority.
- `cpo_memberships` grants staff authority inside exactly one CPO.
- `customers` is the credential-owning app-user account local to one CPO. The
  same email may register under several CPOs; credentials, profile, lockout,
  OTP and sessions never cross CPOs.
- CoW Drivers have their own CPO-local login plane (`src/driverauth`); a Driver
  is never CPO staff or a customer.

| Plane | Scope | Trusted tenant context | Authority |
| --- | --- | --- | --- |
| Platform | `PLATFORM` | None | Explicit `platform_admins` row |
| CPO staff | `CPO` | Session `cpo_id` | Active membership plus the route capability |
| App user | `CUSTOMER` | Session `cpo_id` and `customer_id` | Active tenant customer |
| Driver | Driver session | Session `cpo_id` and driver account | Driver account state (roster, duty) |

Never turn a customer into CPO staff, never treat a CPO as a user role, and
never let a request body, query parameter or arbitrary header select tenant
scope.

CPO administrative login accepts only email, password and scope in JSON. For
CPO scope, `X-CPO-App-ID` selects an active CPO and the user's active
membership in that exact CPO grants authority; JSON `cpo_id` is rejected. OTP
verify/resend and refresh cannot reselect the CPO. See
[authentication](../../AUTHENTICATION.md#start-cpo-login).

## CPO Security Rules

1. CPO endpoint authority is the documented capability, evaluated against the
   active membership and its overrides. Roles are source-controlled defaults;
   explicit `DENY` wins over every default.
2. `OWNER`, `OPERATOR` and `VIEWER` are role-default bundles, not standalone
   authorization decisions. Frontends use `GET /cpo/access/me`.
3. Staff management and delegation enforce their documented capabilities and
   keep primary-admin protections.
4. A CPO business request requires a validated CPO bearer session and the
   current `X-CPO-App-ID`.
5. `X-CPO-App-ID` is non-secret application identity metadata. It validates
   the authenticated tenant; it never authenticates a caller or selects a CPO.
6. Login, refresh, password and `/api/v1/auth/me` avoid the app-ID catch-22;
   login, refresh and `me` return the current app ID.
7. Temporary-password CPO sessions cannot use business APIs until the
   password is changed.
8. Every tenant-owned query, mutation, job, cache key, event, file and
   broadcast keeps the trusted `cpo_id` context.
9. Cross-CPO references return not found or a documented scoped error; never
   reveal that another tenant owns an identifier.
10. A platform SuperAdmin does not automatically receive tenant-business data,
    CoW Driver documents or decrypted Razorpay access.
11. HTTP logging uses only the safe schema in
    `docs/contracts/internal/http-request-logging.md`. `LOG_LEVEL=DEBUG` never
    permits payload, credential, personal-data, query, raw-path or raw-error
    logging.

## CMS Versus OCPP HAL

The OCPP HAL (`ocpp-hal-go-new`) is a separate application and database. It
owns OCPP sockets, protocol state and correlation, live charger/connector
protocol state, raw meter communication, command delivery, device recovery and
the exact OCPP transaction ID. The CMS owns identities and authorization,
commercial hub/charger/connector projections, tariffs, taxes, wallets,
settlement, reporting, audit and durable CMS charging-session projections.

CMS to HAL calls go through `src/halclient`; HAL facts arrive at
`POST /v1/hal-facts` (`src/halops`). Read
`docs/integrations/cpo-hal-operational-capability-manual.md`,
`docs/integrations/ocpp-hal-boundary.md` and
`docs/integrations/charger-operation-recovery.md` before changing HAL-backed
charger, connector, live-state, charging-session, operational-event or SSE
behaviour.

Forbidden shortcuts:

- do not embed or copy the HAL into this process;
- do not write the HAL database or share ORM models;
- do not infer successful command delivery from a CMS row update;
- do not invent or replace a HAL transaction ID;
- do not use browser/WebSocket presence as durable session truth;
- do not implement remote start/stop without idempotency, correlation, retry,
  restart recovery and reconciliation.

The HAL allocates a positive signed 32-bit OCPP transaction ID; the CMS stores
it as PostgreSQL `integer` / Go `int32` and some payloads carry it as a decimal
string. Preserve the exact value; never substitute a CMS UUID.

Charger operations use one fenced dispatcher for HTTP and background recovery:
only definitely unattempted rows may dispatch; attempted rows use exact-ID
reconciliation.

## Evidence Before Assumptions

The presence of a table or Go model does not mean its workflow exists. Trust
evidence in this order:

1. applied SQL constraints and indexes;
2. current route wiring;
3. handler/service queries and transactions;
4. tests and verification scripts;
5. OpenAPI and human contracts;
6. filenames and legacy names last.

The old CMS is reference evidence, not architecture to restore. When legacy
behaviour must be preserved, inspect the real tables, queries, payloads and
flow, find the actual invariant, and reimplement it inside the current
ownership model without global roles, cross-tenant assumptions or direct HAL
database writes.

Do not assume: a model means an API exists; all persisted CPO roles are
callable; the app ID is a secret or tenant selector; a platform SuperAdmin may
read tenant business data; charger creation proves HAL mapping or online
state; CMS status is live protocol truth; mutable tariff rows are safe for
completed-session billing; a callback is delivered exactly once; one happy
path proves restart/retry correctness; a unit test proves PostgreSQL
constraints or HTTP wiring; documentation may be updated later.

## Executing a Slice

1. **State the observable outcome** in one sentence, including who may call
   it and what tenant isolation it guarantees.
2. **Map the whole affected surface:** migration and constraints, models and
   constants, principal helpers, request/response schema, validation, service
   decision, transaction and locking, tenant-scoped queries,
   audit/event/mail/outbox, handler and route registration, OpenAPI and human
   contract, focused and PostgreSQL tests, route/OpenAPI parity, development
   plan, work item and ADR.
3. **Define failure behaviour before coding:** duplicates, concurrency,
   not-found versus conflict, rollback boundaries, retry and idempotency,
   crash and restart, downstream outage, and what a client does after a
   timeout or stale state.
4. **Implement the smallest complete vertical slice.** No TODO handlers, fake
   success, unregistered routes, undocumented payloads, or events without
   consumers and recovery. Do not mix in unrelated cleanup.
5. **Verify narrow to broad** with the commands in `AGENTS.md`. PostgreSQL
   tests run only against a disposable `TEST_DATABASE_URL`
   (`scripts/test-local-postgres.ps1` creates throwaway clusters).

## New Endpoint Checklist

Every new endpoint includes, where applicable: stable method/path and
operation ID; authentication on the correct session plane; app-ID validation;
the documented capability; trusted tenant derivation; request-size and
strict-JSON behaviour; field validation and normalization; same-CPO checks on
related records; transaction and lock boundaries; idempotency or explicit
retry semantics; audit and durable event/outbox behaviour; the canonical
error envelope, status and code; route wiring; OpenAPI request, response,
errors, examples, auth, description and `x-tagGroups` actor group; the human
contract; focused tests, route/OpenAPI parity and PostgreSQL verification.

## Tenant-Isolation Checklist

Before completion, prove that: the CPO ID comes from a validated principal;
every base query carries the trusted CPO scope; every related ID is checked
within the same CPO; composite foreign keys enforce cross-table tenant
ownership where needed; pagination cursors cannot escape filters or tenant
scope; background jobs carry CPO context; audit records use the correct actor
and CPO; events carry safe metadata only; any cache, file or realtime channel
is CPO-scoped; errors never reveal another tenant's row; platform, customer
and Driver sessions cannot call CPO staff operations; suspended-CPO behaviour
matches the operation's recovery needs.

## Database and Migration Rules

- PostgreSQL is durable truth. Applied migrations are immutable: change
  behaviour with the next forward migration.
- Prefer additive, backward-compatible migrations; new CoW migrations ship a
  guarded DOWN that refuses once new data exists.
- Never drop, truncate or broadly delete without explicit human approval.
- Use composite keys and foreign keys to protect tenant relationships.
- Use exact numeric types for money and tax; never binary floating point.
  Billing energy is integer Wh.
- Put a business mutation and its audit/event/outbox work in one transaction.
- Enforce concurrency invariants with constraints and idempotency keys, not
  only application pre-checks.
- Before a deploy that adds migrations, rehearse them on a copy of the VPS2
  database (`docs/guides/operations/dev-hosting.md`).

## API and Error Conventions

- JSON media type, strict decoding, one JSON object, bounded body.
- Errors use `{"error":{"code":"...","message":"..."}}`.
- Protected credential and profile responses use `Cache-Control: no-store`.
- UUIDs are server-generated unless a contract says otherwise.
- Times are RFC3339 UTC. Exact decimals are JSON strings.
- Collections are bounded and prefer stable keyset cursors.
- GET is safe and side-effect-free.
- Unknown fields and invalid enum values are never silently accepted.
- Never expose password hashes, OTPs, tokens, encrypted payloads, provider
  secrets, internal mail bodies or unnecessary tenant PII.

Use OpenAPI and the human contract for exact field rules; do not guess from
model JSON tags.

## Definition of Done and Final Report

A slice is done only when the initiating call reaches the intended decision;
validation, auth, capability, app ID, tenant scope and ownership hold; durable
state and invariants are correct under concurrency; side effects share the
required transaction boundary; duplicate, retry, timeout, crash, restart and
reconciliation behaviour is explicit; every producer and consumer agrees on
the contract; focused, PostgreSQL, route/OpenAPI, full Go, vet and diff checks
pass; Swagger shows the same operation; descriptive docs match reality;
unrelated human work is untouched; and nothing was published or deployed
without explicit permission.

The final report states: behaviour delivered; files and surfaces changed;
tenant/auth/HAL decisions; migrations and data implications; commands and tests
actually run; what was not verified and why; compatibility and client
implications; commit/push/deploy status; and the next sensible slice (not
automatically approved). If a fact cannot be established from the repository,
inspect further or report the uncertainty instead of inventing it.
