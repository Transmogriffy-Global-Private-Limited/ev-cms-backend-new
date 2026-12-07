# Development Plan

## 2026-11-27 - CoW Run 2B local source and focused PostgreSQL 17 acceptance; VPS2 pending

- **Verified by owner on Windows:** exact 16-path CoW Run 2B candidate at base `4ba588c8324bddc3a2f06405eae0eb075d403422` passed Go 1.25.3 full tests (`-p 1 -count=1`), vet, build, PowerShell documentation verifier, Gin/OpenAPI route-parity test and `git diff --check`. The submitted output ended `RUN2B_SOURCE_GATES=PASS`.
- **Disposable database:** the checked runner reported a new private localhost-only PostgreSQL 17 cluster; all 80 migration records through `000082`, migration replay, four required focused integration tests, checks/tenant FK, legacy nulls and version semantics, invalid direct SQL rejection, guarded DOWN refusal and private-cluster removal all passed. User output ended `COW_RUN2B_PG17_ACCEPTANCE=PASS`. Detailed local `SUMMARY.json`/step logs have not been independently inspected here.
- The existing `vehicles` table/five customer routes are extended additively with nullable customer-declared EV charging metadata and a positive `version`; saved and temporary CoW vehicle snapshots copy declarations independently. No fabricated charger compatibility, new customer vehicle registry, ServiceJob, HAL action or new HTTP operation. Existing customer/CPO tenant authority preserved.
- **Not VPS2 verified:** migration `000082` has not run on the populated PostgreSQL 19 development database, the new binary has not been deployed, and authenticated customer HTTP E2E, parallel PATCH-race stress, physical charger/HAL, SMTP and longer-running worker/recovery evidence remain separate. The 26 Nov Run 1/2A VPS2 release remains the last documented live state.
- Contract: `docs/contracts/api/cow-customer-vehicle-compatibility.md`; source work item: `docs/work/archive/WI-20261127-cow-run2b-vehicle-compatibility.md`. Git publication and VPS2 activation require separate explicit approval and verification.


## 2026-11-26 - Historical CoW source roadmap (superseded by 27 Nov source acceptance)

- **Run 1 source accepted:** `f2be703b1d200eb0173c64ba655124496fb2755c` (module entitlement + CPO access + CoW permission registry), 3 routes and migration `000080`.
- **Run 2A source accepted:** `77d2d85885d2fa4db8559ccbeb7c8049a0d9f974` (six customer address routes, default/versions, internal copied-value service context, `000081`); uses pre-existing `/api/v1/app/profile` and `/api/v1/app/vehicles`, not a second identity/vehicle registry.
- **Run 2B was not yet implemented at this 26 Nov checkpoint:** substantiate the actual EV charging-compatibility metadata needed by CoW, then extend existing vehicle storage/HTTP/snapshot models non-breakingly with tenant isolation and tests. Avoid speculative battery/connector assumptions.
- Later dependencies: driver onboarding, fleet, scheduling, ServiceJob and dispatch. ServiceJob must freeze validated address/EV snapshots when created. No Run 2A public job/quote, promotion, charger/HAL or payment endpoint exists.
- Source verification and disposable PG17 integration do not establish VPS2 deployment or physical device behavior. See the archived Run 1/2A work items.

## 2026-09-23 - Customer-to-own-CPO support deployed

- The CUSTOMER_CPO support source slice and migrations 72, 73, and 74 were
  rehosted from `ea0f8fe5d5a3c99370be3e86963408b475ee15f7` after a validated
  pre-migration database dump. Runtime verification passed for health,
  readiness, OpenAPI/Swagger, unauthenticated route boundaries, process hash,
  current workers, and Caddy. SMTP delivery, HAL, physical-charger acceptance,
  and the disposable PostgreSQL integration gate remain outside this evidence.
- The archived [release work item](work/archive/WI-20260923-customer-cpo-support-rehost.md)
  and [hosting record](guides/operations/dev-hosting.md) contain exact
  rollback, migration, configuration, and verification details.

## 2026-09-22 - Customer-to-own-CPO support

- Source implementation adds the distinct CUSTOMER_CPO durable support channel
  on top of the CPO_PLATFORM core. It is tenant/customer scoped, capability
  gated, idempotent, and has no Platform-support visibility. Migration 72 adds
  channel/customer/actor constraints and safe rollback refusal; migration 73
  binds CUSTOMER message/event actors to the ticket's exact customer owner; and
  migration 74 prevents a ticket-owner change from cascading into that immutable
  historical actor identity. Source checks are recorded in the archived support,
  actor-ownership, and owner-immutability work items; PostgreSQL-gated tests
  were skipped because no disposable `TEST_DATABASE_URL` was selected.
  Deployment and live migration are not part of this plan entry.

## 2026-09-21 - Customer-visible charger rating aggregate

- Full customer charger projections expose the current-CPO arithmetic mean of
  session-owned mandatory `overall_rating` rows and their count. The bounded
  read is grouped by authorized charger IDs and rounded only for response
  presentation; no aggregate state, route, CPO surface, or migration is added.
- The session-rating replacement path preserves its frozen CPO/customer/session/
  charger/hub/creation identity. A session has no durable historical hub field,
  so first creation uses the owned charger's then-current hub and never rewrites
  it after a later charger reassignment.

## 2026-09-21 - Customer charging-session ratings

- Customers can read and PUT one session-owned rating only for their own CMS
  session when its durable status is exactly `COMPLETED`. The existing rating
  table and partial session/customer/CPO unique index are reused; no migration,
  rating history, delete route, direct charger review, or public aggregate is
  added.
- Concurrent first PUTs use PostgreSQL's existing partial unique-index predicate
  as the authority. Charger and optional hub identity come from the durable
  owned session and charger, never the request. The existing CPO rating list
  projects the same stored row.

## 2026-09-17 - CPO customer-rating read

- CPO members with `customers.read` can list same-tenant customer ratings with
  bounded filters and keyset pagination. Rating create/update/delete APIs are
  not part of this slice. See the administrative HTTP contract and CPO frontend
  handoff.
- Hosting verification and deployment evidence are recorded after rehost in
  the hosting guide. The read-only API
  is deployed from `64504d5`; no migration or environment change was required.

## 2026-09-16 - Charger serial identity and customer-rating storage

- Non-empty charger serial numbers are unique within their CPO at the database
  boundary. Customer rating persistence is tenant-scoped groundwork; rating
  submission/read APIs remain unimplemented and must be planned separately.
- Migration 71 and the corrected model/API error documentation are deployed;
  see [schema](SCHEMA.md), [hosting record](guides/operations/dev-hosting.md),
  and [release verification](work/archive/WI-20260916-customer-rating-schema-serial-identity.md).

## 2026-09-16 - Durable CMS charger-operation dispatch

- CMS now freezes the dispatch destination and fences pre-delivery claims with
  a lease/token. It commits `DELIVERY_ATTEMPTED` before HAL I/O; possible delivery
  is reconciled by exact CMS operation ID and never automatically replayed.
- HTTP and the bounded background worker share one dispatcher. HAL queue states
  map to CMS `HAL_ACCEPTED`; uncertain operations do not appear completed.
  The dedicated operation POST disables transport replay and redirects.
- Migration 70 conservatively moves old PERSISTED rows to reconciliation;
  it does not reconstruct historical mappings. Deployed on source `8cd65ae`
  after a validated database dump; see the [hosting record](guides/operations/dev-hosting.md)
  and [verification record](work/archive/WI-20260916-charger-operation-recovery.md).
- See [the recovery contract](integrations/charger-operation-recovery.md) and
  [work item](work/archive/WI-20260916-charger-operation-recovery.md) for state
  invariants, rollout precautions and verification evidence.



## CPO administrative login simplification (2026-09-16)

Implemented App-ID selection for initial administrative login, with active
membership authority and immutable internal tenant context through OTP/session
flows. The frontend no longer sends a login CPO UUID. See
[authentication](AUTHENTICATION.md#start-cpo-login) and the
[verification record](work/archive/WI-20260916-cpo-admin-appid-login.md).
The verified runtime rehost is source revision `2440378`; no migration was
required. The active binary hash, retained rollback binary, and live checks are
recorded in [the development hosting guide](guides/operations/dev-hosting.md).

## Project Objective

Build a maintainable CMS that TransEV can sell to CPO organizations so each CPO
can manage its staff, customers, charging network, pricing, charging sessions,
and financial operations without accessing another CPO's data.

## System Boundaries

- The CMS owns platform administration, CPO tenancy, people and access,
  commercial network data, tariffs, customer accounts, charging-session
  projections, billing, and reporting.
- The separate Go HAL owns OCPP connections, charger protocol state, exact OCPP
  transaction identifiers, raw meter communication, command delivery, and
  protocol recovery.
- The services integrate through authenticated and idempotent APIs. They do not
  share database ownership.

## Architectural Direction

- Go modular monolith
- PostgreSQL as durable source of CMS truth
- Gin HTTP API
- GORM for application persistence
- Explicit versioned SQL migrations
- Source-controlled CPO permission catalog with role defaults and narrowly
  auditable per-membership ALLOW/DENY overrides; DENY takes precedence
- Loopback-only local development listener by default

## Permanent Engineering Invariants

- A CPO is a tenant organization, not a user role.
- Administrative login identity is global; app-customer identity, credentials,
  profile, and sessions are local to one CPO.
- Platform superadmin authority is separate from CPO membership.
- CPO suspension blocks new tenant operations but must never prevent completion,
  stopping, callback ingestion, or billing of an already active session.
- Money will use an exact representation and energy used for billing will use
  integer Wh.
- The CMS never invents or replaces a HAL-issued OCPP transaction identifier.
- CPO transaction/session reads retain CMS session identity while exposing HAL
  and OCPP identifiers only as explicitly labeled protocol evidence.
- Runtime worker reporting distinguishes a logical worker role from its
  ephemeral process instance. The status API projects one authoritative current
  instance per logical worker; durable historical rows are not current health.
- Tariffs own commercial pricing only; active tax is resolved from the charger
  hub's same-CPO GST assignment. A zero price or tax rate is configured data,
  never evidence that a required tariff or GST is missing.
- A hubless charger is provisioning-only: it cannot be active or
  customer-visible, in application writes or PostgreSQL constraints.
- Charging-session invoices are downstream CMS documents: financial finality
  is exactly `COMPLETED` plus `SETTLED`; their worker, artifact, and email
  lifecycle must never mutate charger, HAL, wallet, payment, or settlement
  truth.

## Development Phases

### Phase 1: Foundation

Objective: establish a compilable service, durable migrations, CPO tenancy,
identity, fixed staff roles, customer membership, the complete supplied CMS
domain schema, and project verification.

Completion criteria:

- Service starts with an explicit database connection.
- Versioned migrations are applied once and recorded.
- Platform admins, CPOs, CPO memberships, and customers have enforced database
  relationships.
- Settings, groups, hubs, chargers, connectors, tariffs, GST, favorites,
  wallets, transactions, sessions, payments, and audit logs are represented.
- Health endpoints distinguish process health from database readiness.
- Focused and repository-wide Go checks pass.

### Phase 2: Authentication and CPO administration

Depends on Phase 1.

Objective: authenticate users and allow a platform superadmin to provision,
activate, suspend, and recover CPOs while the first CPO ADMIN manages the
initial tenant surface. Staff management remains a later explicit feature.

### Phase 3: Charging network inventory

Depends on Phase 2.

Objective: manage tenant-owned hubs, chargers, and connectors and define the
minimal charger-directory contract with the separate HAL.

### Phase 4: Customers, access tokens, and tariffs

Depends on Phase 3.

Objective: manage CPO customers, RFID/idTags, customer groups, immutable tariff
versions, and tax rules.

### Phase 5: Charging lifecycle and HAL integration

Depends on Phases 3 and 4.

Objective: implement durable remote-command intents, idempotent HAL callbacks,
exact transaction-ID preservation, session recovery, and reconciliation.

### Phase 6: Wallet and billing

Depends on Phase 5.

Objective: calculate immutable session charges and settle them through an
atomic, idempotent wallet ledger.

## Current Execution

Current phase:

- Phases 5 and 6: first CMS HAL charging vertical.

Active work:

- `docs/work/archive/WI-20260904-cpo-charger-operations.md`.
- `docs/work/archive/WI-20260812-cms-hal-operational-capabilities.md`.
- `docs/work/archive/WI-20260826-customer-selected-session-limits.md`.
- `docs/work/archive/WI-20260901-charging-transaction-trace.md` root-identity
  enrichment remediation.

Recently completed deployment: charging-session invoices, including the
presentation, issuer/hydration, PDF redesign, PDF presentation polish,
GST-breakdown/header-centering, single-page V3 layout, and tariff-basis follow-up
releases.
The deployed revision, migration, private storage boundary, runtime verification,
and remaining SMTP/database-test limits are recorded in `docs/guides/operations/dev-hosting.md`; detailed implementation records
are `docs/work/archive/WI-20260911-charging-session-invoices.md`,
`docs/work/archive/WI-20260914-invoice-customer-presentation.md`, and
`docs/work/archive/WI-20260914-invoice-hydration-issuer.md`, and
`docs/work/archive/WI-20260914-invoice-pdf-uiux.md`, and
`docs/work/archive/WI-20260914-invoice-pdf-presentation-polish.md`, and
`docs/work/archive/WI-20260915-invoice-breakdown.md`, and
`docs/work/archive/WI-20260915-invoice-one-page.md`, and
`docs/work/archive/WI-20260915-invoice-tariff-basis.md`.

Approved current slice:

- Extend the existing customer start-intent, wallet-hold, HAL command, and
  charger-fact lifecycle with one optional customer-selected energy, time, or
  money limit. Tariff billing basis remains independent from the selected stop
  limit; no parallel charging flow is permitted.

- Add a side-effect-free User App `can_charge` projection for normal AUTO
  starts. It must share current StartCharging semantic predicates where safe,
  remain distinct from operational availability, preserve POST as locked final
  authority, and expose one bounded public-charger-ID REST/SSE batch surface.

Current implementation state:

- The repaired CPO charging-session list contract is deployed in CMS revision
  `6d9d15a` without a new migration. Generic and legacy pagination, sorting,
  filters, nullable-time traversal, and active-session usage semantics passed
  runtime contract verification; PostgreSQL integration remains pending without
  `TEST_DATABASE_URL`.

- The earlier emergency correction source checkpoint for the deployed `2ad082f` CPO
  charging-session filter/sort implementation does not yet provide a coherent
  HTTP-to-SQL contract. The source repair restores legacy pagination, typed
  cursor validation, exact strict/inclusive bounds, created-at predicates,
  stable duration pagination, nullable end-time traversal, and matching
  active-session usage semantics. Focused parser/service and PostgreSQL-gated
  repository coverage were added; the latter skips until a disposable
  `TEST_DATABASE_URL` is selected. The repair is deployed as recorded above;
  no migration was required.

- Charging-session stop provenance is deployed in CMS revision `db16078` with
  migration `000068` applied and 242 OpenAPI operations. The additive
  requested-stop and charger-reported OCPP stop fields use the conflict-safe
  completion/reconciliation finalizer; no historical provenance is fabricated.
  Paired HAL, PostgreSQL lifecycle, virtual-charger, and physical OCPP
  verification remain pending.

- Deployed reconciliation checkpoint: an open materialized CMS session can
  now recover from the paired HAL's existing exact transaction-by-HAL-ID view
  through the same completion/settlement finalizer as fact ingress. This is
  bounded automatic recovery only; the published fairness follow-up is
  `3ea7b76` on top of `ced8b65`. Source migration `000067` gives the existing
  worker a durable circular candidate cursor so bounded active/404/transport
  observations cannot starve later sessions. Invalid/mismatched successful
  reads and contradictory terminal evidence retain occupancy as
  `RECONCILIATION_REQUIRED`; 404, timeout, 5xx, unavailable, and genuinely
  active evidence remain non-terminal. No HAL change is required. Disposable
  PostgreSQL recovery/fairness coverage remains pending until a
  `TEST_DATABASE_URL` is selected. Migration `000067` is applied in the
  development database and runtime revision `4b43e58` is active.

- CPO customer visit counts are implemented and deployed under
  `GET /api/v1/cpo/customers/visit-counts`. The read is CPO-scoped, supports
  bounded customer search and keyset pagination, and returns only completed or
  reconciliation-required session aggregates. Runtime revision `b21020e`
  plus contract alignment is active with 242 OpenAPI operations.

- CPO charger operations are implemented and deployed in CMS revision
  `0f79230` with migrations `000061` and `000062` and 233 OpenAPI operations: typed Reset,
  UnlockConnector, ChangeAvailability, ClearCache, Get/ChangeConfiguration,
  and allowlisted TriggerMessage use the existing `halops -> halclient -> HAL`
  boundary. Dedicated operation records, exact-ID reconciliation, and contract
  verification are complete for the CMS runtime. The paired HAL runtime,
  PostgreSQL lifecycle integration, and physical OCPP acceptance remain
  unverified; the active work item retains those follow-ups.

- CPO charger-operation history/audit listing is implemented and deployed in
  CMS revision `0f79230` with migration `000062` and 233 OpenAPI operations:
  CMS-owned keyset pagination, safe enrichment, bounded operation filters, and
  ChangeConfiguration value redaction extend the active charger-operations
  work item. The list requires no HAL route or runtime action. PostgreSQL
  lifecycle integration, paired HAL runtime, and physical OCPP acceptance
  remain unverified.

- Per-operation OCPP protocol evidence is implemented and deployed in CMS
  revision `81e1814` with migration `000063` and 235 OpenAPI operations. Each
  operation has a distinct trace ID, reuses the
  existing trace outbox/ingress, exposes only its CPO-scoped grouped safe
  exchanges, and adds audited GET_CONFIGURATION without changing the legacy
  configuration read. CMS migration `000063` is applied; HAL migration `021`
  remains a separate counterpart deployment. PostgreSQL, paired-service, and
  physical OCPP verification remain pending without a disposable environment.

- TriggerMessage follow-on diagnostics are now deployed in the CMS runtime
  revision `7e5ea97` with 242 OpenAPI operations and no new CMS migration; the
  database remains through `000067`. CMS rehost and health, contract, worker,
  Caddy, and journal verification passed. The paired HAL runtime, migration
  `022`, PostgreSQL lifecycle, virtual-charger, and physical-OCPP verification
  remain pending.

- The TriggerMessage follow-on diagnostics design has an indexed durable
  HAL window migration (`022`, not applied) and no new CMS command or worker.
  HAL atomically persists the window with its `CALLRESULT` `Accepted` trace
  and outbox record before later operation completion, so immediate follow-on
  traffic is not lost. A window transitions only `OPEN -> OBSERVED` or
  `OPEN -> CLOSED`; the first durable outcome is final. CMS
  derives acceptance from that delivered trace; it returns `NOT_OBSERVED` only
  after matching delivered HAL closure, while missing delivery remains
  `PENDING` beyond the nominal deadline. Its positive-first scan remains
  defensive compatibility handling, not a correction of contradictory closure.
  The temporal observation does not establish causation or mutate operation,
  charging, connector, or commercial state. The CMS rehost is recorded above;
  HAL rehost/deployment, PostgreSQL, paired-service, and hardware verification
  remain pending without `TEST_DATABASE_URL` and a test charger.

- CPO vehicle listing is implemented and deployed with migration `000064`.
  The CMS-owned vehicle table is CPO/customer scoped through foreign keys and
  indexes, and `GET /api/v1/cpo/vehicles` is read-only with keyset pagination.
  The audited `GET_CONFIGURATION` catalog correction is deployed with
  migration `000065`; live and source OpenAPI each expose 236 operations.
  Runtime revision `219c5b1` plus the embedded OpenAPI correction is active.
  PostgreSQL lifecycle integration, paired HAL delivery, and physical OCPP
  verification remain pending without a disposable environment.

- Customer vehicle CRUD is implemented and deployed under the active work
  item `docs/work/archive/WI-20260908-customer-vehicle-crud.md`. Migration
  `000066` enforces the composite vehicle/customer tenant relationship, and
  the five customer routes are active in runtime revision `f6dc9a0` with 241
  OpenAPI operations. PostgreSQL lifecycle CRUD verification remains pending
  without `TEST_DATABASE_URL`.

- Customer AUTO-start chargeability is implemented and deployed under the
  archived work item
  `docs/work/archive/WI-20260903-customer-chargeability-projection.md`. It is
  an additive, side-effect-free customer projection and batch REST/SSE
  contract; source checkpoint `01cd88d` passed repository verification and is
  included in runtime revision `b79a3e5` with 232 OpenAPI operations. It does not
  alter StartCharging's transactional authority; no migration or data mutation
  was required.

- Mail-outbox template-catalogue correction is deployed under
  `docs/work/archive/WI-20260831-mail-outbox-template-catalog.md`. Migration
  058 is applied on the development database with historical rows preserved by
  its `NOT VALID` constraint.

- User App realtime projection correction is deployed under
  `docs/work/archive/WI-20260831-userapp-realtime-projections.md`: preserve the
  generic retained operational-event feed for compatibility while adding
  complete customer live-session and selected-charger SSE projections. The
  slice also corrects the CPO live-session watermark-before-snapshot ordering.
  Migration 058 and runtime deployment are recorded in the current project
  state; no direct data repair was required.

- CPO live-session snapshots and SSE payloads now expose
  `ocpp_transaction_id` from the durable transaction projection. Runtime
  revision `320d489` is deployed with migration 058; service/readiness,
  public routing, Swagger/OpenAPI (217 operations), Caddy, and post-rehost
   checks pass.

- Live charging financial and usage projections are deployed in runtime
  revision `d635446`. Customer and CPO reads use the shared immutable
  tariff/tax snapshot evaluator; projected amounts remain distinct from final
  settlement totals. No migration or data repair was required. Readiness,
  public routing, Swagger/OpenAPI (213 operations), Caddy, and post-rehost
  checks pass.

- The CPO customer aggregate wallet read is deployed in runtime revision
  `b6b723d`. Session usage/count and wallet balance are loaded independently,
  preserving stable zero values for missing rows; no migration or data repair
  was required. Readiness, public routing, Swagger/OpenAPI (213 operations),
  Caddy, and post-rehost checks pass.

- The CPO access, mail, subscription-notification, and support-product
  completion correction is implemented under
  `docs/contracts/api/administrative-http-api.md` (former plan cpo-access-mail-support-completeness). It replaces broad CPO
  ADMIN route gating with live capability decisions; establishes semantic mail
  templates and safe frontend links; delivers lifecycle notices through the
  durable outbox; and turns support into a bounded, auditable workflow.

- The support core, notification completion, and semantic mail correction are
  published on `main` and `anubhab-work` at
  `256aa8975fa07dc032dd779c8eb4b0d93a3b1a73`:
  migration 057, immutable lifecycle history, guarded transitions, locked
  idempotent replies, bounded cursor queue summaries, detail history, strict
  request decoding, OpenAPI, and PostgreSQL-gated integration coverage.
  Ticket creation, platform replies, and platform resolved/closed/reopened
  mutations now atomically queue privacy-safe mail intent; CPO activity is
  published through the durable platform-event stream and SMTP remains
  asynchronous. Migrations 56 and 57 are applied; runtime revision `b6b723d`
  is active with the 213-operation API. Readiness, public routing, Swagger,
  Caddy, and post-rehost startup checks pass.

- Customer-selected charging limits now retain independent threshold
  provenance through the existing start-intent/wallet-hold/HAL lifecycle.
  Migration 055 is applied; runtime revision `e8ff810` is active with the
  211-operation API. Readiness, public routing, Swagger/OpenAPI, Caddy, and
  post-rehost startup checks pass. Physical charger and disposable PostgreSQL
  coverage remain pending.

- The existing platform support desk now has a complete SuperAdmin workflow
  handoff. It makes the durable CPO-to-platform conversation boundary, full
  thread/list ordering, reply/status semantics, retries, privacy, and absent
  product features explicit; the OpenAPI contract now correctly declares that
  CPO support needs both its bearer and app-ID credentials. This is a
  documentation/contract correction only, with no runtime or data change.

- CPO live-session snapshots now include duration, display customer name, and
  canonical connector UUID in runtime revision `e6c0ebb`, with migrations
  49–53 still applied. No migration or data repair was required; public
  readiness, protected live-session access, and the 210-operation contract
  pass.

- CPO analytics period/date filters are rehosted in runtime revision `f432f45`
  with migrations 49–53 still applied. The OpenAPI contract documents the
  optional query parameters and 400 response; no migration or data repair was
  required. Public readiness, protected analytics access, and the 210-operation
  contract pass.

- The CPO live-session primary route is now full-snapshot SSE, with the JSON
  recovery snapshot at `/snapshot`, in runtime revision `d3ac043` with
  migrations 49–53 applied. The service is enabled behind Caddy, public
  readiness and docs routes pass, and the live OpenAPI contract contains 210
  operations. No new migration was required.

- Optional charger-provided SoC telemetry is deployed: HAL `transaction.soc`
  facts now project nullable first/latest SoC, observation time, and an
  independent sequence into charging sessions. Customer detail/history and
  operational invalidation expose observed SoC without estimating it. Migration
  48 is applied; disposable CMS/HAL/cpconsole acceptance remains pending.

- The current deployment also exposes enriched CPO charging-session list/detail
  projections, active-session live kWh overlays, and the SuperAdmin CPO
  customer-intelligence route. Session reads also hydrate an incomplete charger
  relation through the connector-owned relation. These changes require no
  additional migration; runtime revision `a085f29` is active with migrations
  45-54 applied. Migration 53 preserves three existing legacy CPO legal-
  identity rows with `NOT VALID` database checks while enforcing new and
  updated rows; the authoritative correction and later constraint validation
  remain a follow-up operation.

- Charging lifecycle repair is deployed: migration 45 gives connector occupancy to an
  unmaterialized start intent before materialization and to a single active,
  stop-pending, or reconciliation-required session afterwards. Completion
  settlement, wallet reservations, STOP reconciliation, and HAL transaction
  lookup now have explicit recovery invariants. Runtime revision `c6b79d4` is
  active with migrations 45-46 applied; disposable PostgreSQL occupancy tests
  remain skipped without `TEST_DATABASE_URL`.

- ChargingSession persistence correction is deployed: `TotalKWh` now has an
  explicit `column:total_kwh` mapping, backed by migration-aligned
  acronym-column and PostgreSQL-dialect dry-run insert regressions. The
  existing database schema is authoritative and unchanged; runtime revision
  `c6b79d4` is active with migrations 45-46 applied.
- HAL command-response contract hardening is deployed: malformed 2xx command
  bodies fail closed, HAL identity is never persisted as zero UUID, and
  authoritative start reconciliation repairs the historical zero sentinel as
  unknown. Runtime revision `c6b79d4` is active; migrations remain through
  `000046_auth_challenge_and_readiness_invariants.up.sql`. Disposable PostgreSQL recovery and
  dual-service physical acceptance remain required for full closure.
- Source now classifies deterministic HAL fact projection rejections as 4xx/409
  and uses the existing exact HAL transaction-by-start-intent socket to recover
  old unmaterialized starts through the same materializer as fact ingress. The
  remaining disposable-PostgreSQL and dual-service acceptance work is required
  before this is treated as deployed/verified.
- Charging-start reconciliation correction is deployed: mapping
  is a pre-command prerequisite, attempted-delivery ambiguity remains exact-ID
  reconciliation, and a typed exact HAL command 404 terminalizes only an
  unmaterialized START attempt and releases its HELD hold. STOP remains
  conservative. No migration was required; disposable PostgreSQL verification
  is still required before the work item can close.
- CMS source and the development deployment contain the first client, durable records, shared fact receiver,
  customer polling/start/stop routes, reusable operational projections,
  scoped operational-event replay/SSE, and the CPO live-session full-snapshot
  SSE/recovery routes. Runtime revision `e6c0ebb` is active with a 210-operation
  OpenAPI surface.
  The HAL runtime GORM models explicitly map to the singular migration tables
  `hal_charger_runtime` and `hal_connector_runtime`.
  The HAL v1 provider is
  not configured on this host, and the complete Postgres-to-HAL-to-virtual-
  charger vertical is not verified yet.
- The current deployed release also exposes tenant-scoped CPO charging-session
  list/detail reads with bounded keyset pagination and validated lifecycle
  filters. Revision `c6b79d4` is active with migrations 40-46 applied; the live
  OpenAPI contract contains 209 operations. The CPO wallet transaction read is
  tenant-scoped, newest-first, and cursor-paginated.
- The current deployed release also includes optional committed live charger
  projections on CPO charger list/detail responses. Revision `a5d1af4` is
  active; list reads use the bounded batch liveops reader.
- Migration 39 and the current-worker projection are deployed in revision
  `a5d1af4`; worker status/readiness now ignore superseded historical rows.
- The latest release adds tenant-scoped CPO customer usage/session/wallet
  aggregates and request-boundary tariff enum validation. No migration was
  required; the OpenAPI contract was reconciled to the registered runtime
  routes before rehost.
- The current deployed CMS release additionally contains the User App
  charging-history/detail completion slice: customer/CPO-scoped materialized
  session history, frozen commercial detail, linked settlement projection, and
  session-correlated operational invalidations. It is deployed in clean source
  revision `87b8727` without a database migration; the current start-admission
  hardening is deployed in revision `172bcd4` without a migration.
- The current deployed release includes state-aware GST-to-hub assignment and
  replacement validation from merge revision `4377383`, plus User App
  start-admission hardening in revision `172bcd4`: same-state hubs require
  SGST/CGST, different-state hubs require IGST, and new charging starts require
  fresh `AVAILABLE` connector state.
- The current deployed release includes additive migration thirty-six and the
  CPO charger customer-visibility gate. Customer discovery, direct lookup,
  pricing, and favorite paths require both the charger and published-hub
  gates; the live contract contains 178 operations.
- The current deployed release includes migration thirty-seven and the
  single-target tariff model. CPO tariff scope is derived from nested routes;
  User App hub/charger pricing and charging-start snapshots use explicit
  `USERGROUP > CHARGER > HUB` precedence. The active runtime is revision
  `a9fc32b`, and all tariff target constraints are present in the development
  database.
- The deployed CMS source hardens User App start admission without a
  migration, route, or HAL contract change: a new intent requires committed
  `AVAILABLE` and `FRESH` connector projection state, while same-customer
  active-intent replay remains available before that live-state gate. Connector
  row locking serializes the final active-intent recheck.
- Migration 40 introduced the canonical `price_per_unit` column without
  changing stored tariff values. The active tariff/GST correction now follows
  it with migration 42: energy units become `kwh` while retaining every numeric
  value as a per-kWh price, and Hub-owned GST integrity is enforced across
  assignment and later mutations. See
  `docs/contracts/api/administrative-http-api.md` (former plan tariff-gst-commercial-correction).
- Migration 40 and the tariff semantic correction are deployed in revision
  `9e7af67`: `price_per_unit` is interpreted explicitly as energy/watt-hour,
  time/minutes, or per-session across CPO writes, customer price, admission,
  snapshots, and settlement. The existing HAL/customer duration cutoff is
  unchanged.
- Migrations 41 and 43 and the customer aggregate correction are deployed in
  revision `ceefb21`; settings now retain wallet minimum/buffer defaults and
  every tenant customer receives wallet and zero-usage aggregate values.
- Migration 42 is deployed in the same revision: energy tariffs use the
  persisted `kwh` enum and Hub-owned GST assignment has a unique CPO/GST
  constraint.
- The current CPO release also exposes tenant-scoped analytics, hub-scoped
  charger listing, and charger-transaction reads; all are represented in the
  187-operation contract.
- Tariff PATCH intent and frozen GST settlement validation are deployed in
  revision `0ad2de7`; no migration was required.
- Temporal tariff fallback is deployed: migration forty-four replaces
  the former same-target no-overlap policy with root/open/bounded hierarchy,
  retains UserGroup > Charger > Hub as the primary selector, protects the
  customer-visible Hub root floor, and makes target identity immutable after
  creation. Visible Hub creation follows hidden Hub → root tariff → publish;
  resolver infrastructure errors remain 5xx rather than commercial absence.
  Its direct-DB Hub publication/root-topology race is serialized with the same
  `tariff:<cpo_id>:hub:<hub_id>` advisory transaction key. It is applied on
  the development database. The two requested hubs were removed with their
  hub tariffs and links; their five chargers and connectors remain unassigned,
  hidden, and inactive. The deployed service is revision `38625d9` with 186
  OpenAPI operations.
- CPO charger-transaction reads are deployed in revision `a5d1af4`; no
  migration was required.

Next required slice:

1. Add disposable PostgreSQL lifecycle tests for mapping, fact, projection,
   operational-event, and reconciliation persistence.
2. Run the real loopback HAL and virtual OCPP charger acceptance topology,
   including duplicate, restart, and outage cases.

## Feature Registry

### Feature: Lean tenancy and access foundation

Status: Verified

Phase: Foundation

Objective:

Represent the minimum safe access model: platform superadmins, CPO tenant
organizations, fixed CPO-wide staff roles, and tenant-scoped customers.

Scope:

- Global administrative login identities
- Platform-superadmin marker
- CPO organization and lifecycle status
- Fixed CPO membership roles: owner, admin, operator, viewer
- Tenant-local customer account capacity (superseded by migration twenty)
- Versioned initial migration
- Health and database-readiness endpoints

Non-goals:

- Custom roles or permissions
- Hub-level staff scopes
- Subscription plans and feature entitlements
- Authentication endpoints
- Network inventory
- Charging, HAL callbacks, wallets, payments, or reporting

Acceptance criteria:

- A user can belong to more than one CPO.
- A user's staff role is scoped to a specific CPO.
- A customer account is scoped to a specific CPO.
- Duplicate memberships and normalized customer emails within one CPO are
  rejected by PostgreSQL.
- Invalid lifecycle and role values are rejected by PostgreSQL.
- No tenant-owned data is represented without a CPO identifier.

Verification:

- Model and constants unit tests
- Embedded migration discovery test
- Health-route tests
- `go test ./...`
- `go vet ./...`
- `git diff --check`

### Feature: Complete CMS schema baseline

Status: Verified

Phase: Foundation

Depends on:

- Lean tenancy and access foundation

Objective:

Preserve every business data area in the supplied schema without restoring its
global CPO role or cross-tenant relationships.

Scope:

- User settings and tenant user groups
- Hubs, chargers, connectors, and group access links
- Customer favorite hubs and chargers
- GST profiles and tariffs
- Wallets and wallet transactions
- Charging sessions and payments
- Audit logs
- Matching up and down SQL migrations
- Explicit latest-migration rollback command

Non-goals:

- CRUD or workflow APIs for these tables
- HAL command and callback contracts
- Charging or billing orchestration
- Seed or production data migration from the old CMS

Acceptance criteria:

- Every supplied business model maps to an implemented table or an explicitly
  documented replacement.
- Tenant-owned relationships cannot cross CPO boundaries.
- Financial fields avoid floating-point storage.
- Up and down migrations cover the same table set.
- GORM can parse every model relationship.

Verification:

- Complete-domain migration coverage test
- Up/down pair test
- GORM schema parsing test
- `go test ./...`
- `go vet ./...`
- `git diff --check`

### Feature: Authentication and credential boundary

Status: Implemented

Phase: Authentication and CPO administration

Depends on:

- Lean tenancy and access foundation

Enables:

- Superadmin CPO provisioning
- CPO staff administration
- Every later tenant-scoped API
- Payment-provider integration without exposing provider secrets

Objective:

Provide one secure authentication boundary for global identities, platform
superadmins, and CPO staff, including idempotent superadmin bootstrap, mandatory
email OTP for administrative login, encrypted access tokens, rotating sessions,
password recovery, authorization helpers, and encrypted tenant integration
credentials.

Scope:

- Environment-only, idempotent first-superadmin bootstrap
- Argon2id password hashing and bounded account lockout
- Platform and CPO administrative login scopes
- Durable email OTP challenges and SMTP outbox worker
- Signed-then-encrypted short-lived access tokens
- Opaque, hashed, one-time rotating refresh tokens
- Session listing, current/all/specific-session revocation, and password change
- Enumeration-safe password recovery
- Trusted principal, user, CPO, and role helpers for later APIs
- CPO-admin write-only Razorpay credentials encrypted at rest
- Privileged-operation audit records

Non-goals:

- Public signup, social login, SMS OTP, passkeys, or authenticator-app TOTP
- Custom roles, per-hub staff scope, or a general secret vault
- Payment execution or Razorpay API calls
- Redis, an external queue, or a separate identity service
- Platform-superadmin access to tenant secret plaintext

Acceptance criteria:

- Repeated startup does not duplicate or overwrite the configured superadmin.
- Administrative access requires password plus an unexpired, single-use email
  OTP.
- A protected request uses a fully validated encrypted token and an active
  durable session.
- Refresh-token rotation detects reuse and revokes the affected session.
- Password reset is enumeration-safe and revokes existing sessions on success.
- Eligible recovery mail contains the opaque challenge ID, code, and expiry
  required by reset while the forgot response remains generic.
- Tenant context comes from the verified session, not a client-supplied CPO
  header.
- CPO integration secrets are never returned by an API or stored as plaintext.
- Mail delivery survives process failure and can retry without logging OTPs.

Current verification limitation:

- Administrative and customer recovery emails now carry the opaque recovery
  ID, code, and expiry required by reset. OTP producers now call the canonical
  mail enqueue operation with the complete payload; the lossy OTP-only wrapper
  that dropped `challenge_id` no longer exists. Database-free validation,
  rendering, and full-suite checks pass, and lifecycle coverage consumes
  recipient-visible inputs rather than querying challenge storage. The changed
  PostgreSQL lifecycle has not run in this slice because no explicitly
  disposable `TEST_DATABASE_URL` is configured, so the feature remains
  `Implemented` rather than `Verified`.

Verification:

- Password, encryption, token, OTP, session, middleware, and credential tests
- Embedded migration discovery and up/down pairing tests
- PostgreSQL migration and repository integration verification
- Route-level authentication and authorization tests
- `go test ./...`
- `go vet ./...`
- `git diff --check`

Detailed plan:

- `docs/contracts/api/administrative-http-api.md` (former plan authentication-and-credentials)

### Feature: Manual CPO provisioning and app identity

Status: Implemented

Phase: Authentication and CPO administration

Depends on:

- Authentication and credential boundary

Enables:

- Future CPO staff invitation and membership management after an explicit
  capability design
- Trusted routing for every tenant business API
- Separate onboarding and production application identities

Objective:

Allow platform superadmins to create and control CPO tenants through explicit
manual lifecycle decisions, assign an opaque dummy application ID at creation,
replace it with a live application ID, and require the current ID on
authenticated CPO-scoped business requests.

Scope:

- Create, list, and inspect CPO tenants through platform-only APIs
- Require GSTIN and complete address fields for creation/profile replacement
- Enforce normalized global uniqueness for slug and GSTIN
- Expose an authenticated advisory slug-availability query for FE validation
- Report the exact known slug, GSTIN, app-ID, identity, or administrator
  membership uniqueness cause through stable `409` error codes
- Create or attach the first CPO admin identity and membership transactionally
- Encrypted email job and SMTP delivery of a generated temporary password for a
  new identity, with fail-closed payload validation
- Existing global identity reuse without password reset
- Durable first-login password-change requirement and login reminders
- Server-generated unique dummy app ID on every CPO
- Independent pending, active, and suspended CPO lifecycle
- Superadmin activation and suspension
- Superadmin replacement/rotation of the live app ID
- `X-CPO-App-ID` validation against the authenticated CPO
- Current app ID returned by CPO authentication bootstrap responses
- Audit records for lifecycle and app-ID changes without treating app IDs as
  credentials

Non-goals:

- Tenant subscriptions, platform invoices/payments, or feature matrices
- CPO self-provisioning
- General CPO owner/staff invitation after the first admin
- App ID as an authentication secret
- HAL or payment-provider callback authentication

Acceptance criteria:

- A CPO is created without any commercial access record or payment check.
- CPO, first admin identity/membership, audit records, and onboarding mail are
  committed atomically.
- A new first admin's committed welcome job contains a generated temporary
  password whose plaintext exists only in the encrypted payload, worker/SMTP
  renderer memory, and recipient email. Missing credential data fails the
  transaction.
- An existing identity is attached without changing its password.
- A new first admin must change the temporary password before tenant business
  APIs are allowed; login reminders continue without a password-expiry timeout.
- Creation always assigns a unique dummy app ID and a pending lifecycle status.
- Creation rejects missing/blank GSTIN, address, city, state, or pincode, and
  PostgreSQL preserves the same invariant outside the HTTP boundary.
- Slug availability returns the normalized candidate and current availability,
  while final creation still resolves concurrent uniqueness races.
- Known uniqueness races return a field- or relationship-specific conflict code
  instead of collapsing into an ambiguous CPO conflict.
- Activation permits CPO administrative login while retaining the dummy app ID.
- Superadmin can replace the dummy/current app ID with a validated live ID.
- Only the current app ID is accepted on CPO-scoped business APIs.
- Platform and authentication endpoints do not require a CPO app ID.
- CPO login verification, refresh, and `me` expose the current app ID so a
  client can recover from rotation.
- App ID mismatch never changes the authenticated CPO context.

Verification:

- App-ID generation and validation tests
- Platform route and authorization tests
- Tenant app-ID middleware tests
- PostgreSQL provisioning, activation, suspension, and rotation integration
  tests
- Migration up/down verification
- `go test ./...`
- `go vet ./...`
- `git diff --check`

Current verification limitation:

- The migration-eleven and PostgreSQL CPO lifecycle additions compile but have
  not executed because no explicitly disposable `TEST_DATABASE_URL` is set.
  The strengthened registration contract remains `Implemented` until that
  database verification passes.

Detailed plan:

- `docs/contracts/api/administrative-http-api.md` (former plan cpo-provisioning-and-app-identity)

Architecture decision:

- `docs/decisions/0010-required-cpo-registration-identity.md`

### Feature: Documentation system, OpenAPI explorer, and Hostinger SMTP contract

Status: Verified

Phase: Phase 2: Authentication and CPO administration

Objective:

Make the implemented credential boundary operable without chat history and
configure the production mailbox through an explicit encrypted SMTP transport.

Scope:

- Hostinger implicit TLS on port 465
- Mutually exclusive implicit-TLS and mandatory-STARTTLS configuration
- Educational identity, onboarding, and troubleshooting guides
- SMTP, Razorpay-storage, and HAL-boundary integration records
- Consolidated HTTP, mail-outbox, and environment contracts
- Complete OpenAPI 3.1 schemas for every implemented endpoint
- Embedded same-origin Swagger UI and raw OpenAPI routes
- Bidirectional runtime/OpenAPI operation drift verification
- Repository documentation registration and automated residue checks

Acceptance criteria:

- Mail-enabled startup rejects plaintext, ambiguous, or unpaired credential
  configuration.
- The checked-in example contains only non-secret Hostinger values.
- Documentation separates implemented behavior from future HAL and payment
  orchestration.
- Required documentation and removed configuration names are automatically
  checked.
- `/docs/` permits interactive testing without a CDN and `/openapi.yaml`
  exposes the validated source contract.
- Runtime and OpenAPI method/path sets agree exactly.

Verification:

- `go test ./src/config ./src/mail -count=1`
- `go test ./src/routes -run TestOpenAPIContractMatchesRuntimeRoutesAndServesUI -count=1`
- `.\scripts\verify-docs.ps1`
- `go test ./...`
- `go vet ./...`
- `git diff --check`

### Feature: Safe HTTP request observability

Status: Verified

Phase: Cross-cutting operations

Depends on:

- HTTP route and recovery wiring
- Administrative and customer principal middleware

Objective:

Give operators one safe structured completion record for every request that
reaches Gin and give clients a response correlation ID without copying request
content or credentials into logs.

Scope:

- Always-on newline-delimited JSON logging to stdout
- Server-generated `X-Request-ID` on every Gin response and CORS exposure
- Matched route template, status, latency, response size, and safe client/peer
  address fields
- Trusted authenticated scope/user/CPO/customer/role enrichment
- Stable handled API `error_code` enrichment
- Logging outside panic recovery so recovered `500` requests are recorded
- Correlated panic stack diagnostics without Gin request dumps or panic values
- Explicit log-schema, proxy-trust, and data-exclusion contract
- Developer field-selection, severity, correlation, and no-duplicate-access-log
  guidance
- `LOG_LEVEL=DEBUG` request-start and handled-error component/type diagnostics
  under the same request ID

Non-goals:

- Request/response body, raw path, query, header, email, user-agent, app-ID,
  credential, token, OTP, API-message, database-error, or panic-value logging
- A log database, shipping agent, dashboard, metrics system, or distributed
  tracing
- Application-owned retention or rotation
- A debug mode that logs payloads, raw URLs/queries, header values, secrets,
  personal fields, error strings, SQL, or provider content

Acceptance criteria:

- Every Gin response carries a UUID request ID and emits one completion record.
- Handled errors expose their stable code in the record without their message.
- Authenticated records use only trusted server-established identifiers.
- Direct clients cannot spoof `client_ip` with forwarding headers; only a
  loopback proxy is trusted.
- Recovered panics produce a correlated safe stack diagnostic and an
  `ERROR`/`500` completion record without request content or the panic value.
- Focused leak tests prove bodies, query values, raw path identifiers,
  authorization values, and user agents are absent.
- DEBUG mode adds start/error-classification events without changing any data
  exclusion.

Verification:

- `go test ./src/config ./src/middleware ./src/routes -run 'TestConfig|TestLoadHostinger|TestRequestLog|TestRequestLogger|TestDebugLogging|TestPermissiveCORS' -count=1`
- `go test ./...`
- `go vet ./...`
- `.\scripts\verify-docs.ps1`
- `git diff --check`

Contract:

- `docs/contracts/internal/http-request-logging.md`

Architecture decision:

- `docs/decisions/0011-safe-http-request-observability.md`

### Feature: CPO-scoped customer signup

Status: Verified

Phase: Phase 4: Customers, access tokens, and tariffs

Depends on:

- Authentication and credential boundary
- Manual CPO provisioning and app identity

Objective:

Allow a customer to verify their email and create a tenant-scoped customer
account and wallet through an active CPO application.

Scope:

- Public start, verify, and resend endpoints
- Active-CPO resolution through current `X-CPO-App-ID`
- Durable OTP and encrypted mail delivery
- Transactional CPO-local customer account and INR wallet creation

Non-goals:

- Customer login or session issuance
- Commercial access or payment checks
- Social login, SMS OTP, or app attestation

Acceptance criteria:

- Verification creates exactly one tenant customer and wallet.
- Same-email accounts under different CPOs retain independent credentials and
  profiles.
- OTP, rate-limit, replay, concurrency, CPO lifecycle, and tenant boundaries
  are enforced durably.

Detailed plan:

- `docs/contracts/api/administrative-http-api.md` (former plan customer-signup)

### Feature: Complete app-user authentication boundary

Status: Implemented; PostgreSQL lifecycle verification pending

Phase: Phase 4: Customers, access tokens, and tariffs

Depends on:

- CPO-scoped customer signup
- Authentication and credential boundary

Objective:

Give each active CPO customer a complete, isolated app session lifecycle and
trusted backend principal helpers.

Scope:

- Password plus mail-OTP login
- Signed/encrypted access tokens and rotating refresh tokens
- Customer `me`, session listing/revocation, and logout
- Customer-scoped password recovery and authenticated password change
- Trusted customer/CPO/app-ID handler helpers and a source-compatible customer
  ID alias for older app modules

Non-goals:

- Social login, SMS, TOTP, passkeys, or device attestation
- Customer profile editing (next slice)
- Staff/customer impersonation

Current verification limitation:

- Customer recovery email now delivers the recovery ID, code, and expiry while
  the forgot response remains generic. Unit/rendering/full-suite checks pass,
  but the changed PostgreSQL lifecycle has not run without an explicitly
  disposable `TEST_DATABASE_URL`, so this feature remains `Implemented`.

Detailed plan:

- `docs/contracts/api/administrative-http-api.md` (former plan customer-authentication)

### Feature: Customer app experience

Status: In Progress — profile, published-network, favorites, and informational tariff slices implemented; PostgreSQL lifecycle verification deferred by decision

Phase: Phase 4, then Phases 5 and 6 for HAL-dependent work

Depends on:

- Complete app-user authentication boundary
- Initial CPO network and tariff configuration

Enables:

- Customer self-service profile and station discovery
- Safe customer favorites and server-calculated price display
- A later CMS/HAL customer charging lifecycle
- Wallet, billing, session-history, receipt, notification, and realtime work

Objective:

Build the customer-facing CMS API in coherent dependency order with separate
CPO-scoped customer accounts, while keeping global administrative identities
and the HAL boundary intact.

Initial implementation slice:

- Replace global customer identity reuse with CPO-scoped customer accounts,
  then refactor profile editing to use the existing `X-CPO-App-ID` contract.

Non-goals:

- Changes to CPO ADMIN route ownership or its existing app-ID header
- Live charger availability, remote charging commands, HAL transport, wallet
  mutations, payment execution, or realtime before their durable foundations

Detailed plan:

- `docs/plans/customer-app-experience.md`

Architecture decision:

- `docs/decisions/0013-cpo-scoped-customer-accounts.md`

### Feature: Temporary unrestricted development listener

Status: Verified

Phase: Phase 2: Authentication and CPO administration

Objective:

Allow frontend developers on other machines to reach the CMS and use its APIs
from arbitrary browser origins during the current integration period.

Scope:

- All-interface IPv4 listener through `HTTP_ADDR=0.0.0.0:8080`
- Environment-controlled permissive origins and preflight headers
- Focused enabled/disabled CORS route tests
- Explicit production rollback guidance

Non-goals:

- Disabling authentication, authorization, app-ID, or tenant boundaries
- Production TLS termination or a permanent origin policy

### Feature: Complete superadmin control plane

Status: Implemented

Phase: Phase 2: Authentication and CPO administration

Depends on:

- Authentication and credential boundary
- Manual CPO provisioning and app identity
- Durable encrypted mail outbox

Enables:

- Complete platform operations without tenant-data bypass
- Recoverable mail, notifications, and worker operations
- Reconnect-safe platform realtime
- Operational superadmin frontend

Objective:

Finish the platform-management plane across manual CPO lifecycle, platform
administrators, audit/security, mail/notifications, workers, announcements,
overview, status, and durable realtime delivery.

Current integration contract:

- `docs/guides/workflows/frontend-integration.md` holds the client
  integration rules.

Current source implementation:

- Migration fourteen adds platform-authority status fields and durable
  announcement/notification records; migration fifteen adds tariff effective
  dates and database-enforced overlap protection.
- Governance, security, mail, announcement/notification, overview, and status
  routes are implemented and represented with the CPO user lookup in the
  124-operation source OpenAPI contract. The added CPO charger hub-assignment
  operation requires its documented CPO capability and does not extend
  SuperAdmin authority.
- Focused source tests, route/OpenAPI parity, documentation verification, the
  full Go suite, vet, and diff checks pass.

Verification limitation:

- Disposable PostgreSQL lifecycle execution remains pending because no
  `TEST_DATABASE_URL` is configured. The source implementation is not marked
  `Verified` until migration fourteen and the stateful governance/mail/
  notification flows are exercised against an explicitly disposable database.

Non-goals:

- Superadmin access to tenant business data or tenant secret plaintext
- Platform invoices, platform payments, checkout, provider webhooks, or
  automatic commercial lifecycle
- Redis, NATS, or a separate realtime service

Detailed plan:

- `docs/plans/superadmin-control-plane.md`

Architecture decision:

- `docs/decisions/0007-complete-superadmin-control-plane.md`, as revised by
  `docs/decisions/0008-manual-cpo-access-without-commercial-management.md`

### Feature: Manual platform subscriptions

Status: Implemented

Phase: Phase 2: Authentication and CPO administration

Depends on:

- Platform-superadmin authentication and audit/event operations
- Existing migration-nine retired commercial preservation boundary

Enables:

- Manual plan catalog and immutable published version management
- Manual CPO subscription issue, renewal, state control, and history without
  provider infrastructure

Objective:

Restore the subscription infrastructure as an explicit superadmin-operated
system while retaining the retirement of platform billing. The observed
lifecycle worker expires elapsed periods, and that commercial fact narrowly
blocks only new customer charging starts and wallet recharge orders until a
SuperAdmin records renewal.

Non-goals:

- CPO administrative access control based on subscription status or dates
- Invoice, payment, checkout, collection, webhook, or provider integration
- Scheduled plan changes, period-end cancellation, automatic renewal, trial
  completion, or subscription email
- Feature keys, entitlement overrides, or feature enforcement before a module
  catalog and server-side gates are approved

Detailed plan:

- `docs/contracts/api/administrative-http-api.md` (former plan manual-platform-subscriptions)

Architecture decision:

- `docs/decisions/0012-manual-platform-subscriptions-without-provider.md`
- `docs/decisions/0014-subscription-expiry-customer-command-admission.md`

### Feature: CPO administrator and initial network configuration

Status: Verified

Phase: Phases 2, 3, and the GST/tariff foundation of Phase 4

Depends on:

- Authentication and credential boundary
- Manual CPO provisioning and app identity
- Complete CMS schema baseline
- Platform CPO dependency surface

Enables:

- First CPO frontend development against one unambiguous administrator persona
- Future authenticated CMS/HAL charger-mapping handshake
- Later customer-directory and pricing consumption
- Deliberate future staff-management expansion without changing tenant keys

Objective:

Provide a correct ADMIN-led core CPO administration surface for administrator
identity profile, a read-only tenant organization projection, staff lifecycle,
hubs, chargers/connectors, GST, and tariffs without adding tenant-side
organization mutation or implying HAL integration.

Scope:

- Active CPO staff membership authentication; ADMIN enforcement for core CPO
  administration and provider-integration routes
- CPO staff lifecycle and source-controlled catalog/override data without
  frontend-only authorization
- CPO administrator identity profile read/update
- Session-bound, read-only CPO organization details
- Tenant-scoped network and pricing create/read/update operations
- Bounded charger listing and dependency-safe charger deletion
- Server-generated identifiers and exact decimal pricing/tax values
- Transactional audit evidence
- CPO legal-identity validation: checksum-valid GSTIN, GSTIN-state matching,
  six-digit Indian PIN code, and normalized human-readable CPO/admin fields
- OpenAPI, human contract, educational/integration guidance, and verification

Non-goals:

- App-user/customer changes
- Callable non-ADMIN core administration or provider-integration roles
- Tenant-side CPO organization mutation
- Complete CRUD for every table
- HAL handshake, live charger status, commands, callbacks, or tenant realtime

Detailed plan:

- `docs/contracts/api/administrative-http-api.md` (former plan cpo-admin-network-configuration)

Agent handoff:

- `docs/guides/concepts/backend-engineering-rules.md`
- `docs/guides/workflows/frontend-integration.md`
- `docs/contracts/api/superadmin-permission-matrix.md`

Architecture decision:

- `docs/decisions/0009-admin-only-cpo-authority.md`
- `docs/decisions/0015-cpo-legal-identity-validation.md`

### Feature: CPO customer directory

Status: In Progress

Phase: Follow-up to CPO administration

Depends on:

- CPO administrator and initial network configuration
- CPO-scoped customer signup

Enables:

- CPO visibility into their registered user base.
- Future CPO-side customer support and management workflows.

Objective:

Provide CPO administrators with a read-only view of their registered app
customers, scoped to their own tenant.

Scope:

- Authenticated CPO ADMIN endpoints for listing and viewing customers.
- Keyset pagination and basic search/filter capabilities.
- Safe customer data projection, excluding credentials and sensitive information.

Non-goals:

- CPO-side customer creation, mutation, or deletion.
- Customer group or RFID management.

## Current Execution

Current phase:

- Phases 5 and 6: CMS HAL charging lifecycle and operational projections

Active feature:

- Charging-trace commercial evidence and tenant-scoped hub analytics.

Current implementation slice:

- Deployed customer vehicle CRUD and migration `000066` tenant-integrity
  constraint. Runtime revision `f6dc9a0` is active with 241 OpenAPI
  operations; customer ownership remains authentication-derived and the
  routes do not call HAL.
- Deployed CMS vehicle listing and audited charger-operation catalog
  correction. Migrations `000064` and `000065` are applied; the runtime
  revision is `219c5b1` plus the OpenAPI correction with 236 OpenAPI
  operations. The CPO vehicle read is CMS-owned and does not call HAL.

- Completed and deployed reconciliation extends CPO session list/detail responses with
  snapshot-first tariff price/unit and GST rates plus the durable customer
  start-limit type/value. It uses current tariff/GST only as a legacy fallback,
  preserves the separate tariff billing and customer limit dimensions, and
  keeps start-intent hydration bounded and CPO-scoped. No pricing calculation,
  migration, or data mutation was required. Runtime revision `c6f3ab5` is
  active with migration 060 and 224 OpenAPI operations.
- Deployed charging-trace root identity enrichment: CMS binds the durable
  command identity at command creation and the CMS session, HAL transaction,
  and OCPP transaction identities at authoritative materialization. The
  monotonic diagnostic linkage requires no migration or data repair and is
  active in revision `c6f3ab5`.
- Deployed CPO hub analytics: `GET /api/v1/cpo/hubs/{hub_id}/analytics` first
  validates same-CPO Hub ownership, then returns period/date-filtered session
  aggregates plus the Hub's charger projections. It is read-only, requires
  `analytics.read`, and introduces no migration or HAL dependency.
- Deployed baseline trace slice: additive cross-stack trace evidence. CMS creates an opaque
  trace ID before command delivery, persists sanitized APP/CMS diagnostic
  evidence, exposes tenant-scoped `charging_traces.read` queries, and merges
  the private HAL read as an explicitly partial source. HAL retains
  connector-aware OCPP evidence under the same root (or creates a HAL-owned
  root for a charger-initiated transaction). Trace data is never authority for
  sessions, connector state, wallet/billing, or OCPP acknowledgement. CMS
  migration 000059 is applied and revision `c6f3ab5` is active with 224
  OpenAPI operations. HAL migration 018 and paired reconciliation remain
  pending in the counterpart repository.
- Deployed Task 2 replaces the deployed query-time diagnostic
  merge with a separate HAL trace outbox/worker and CMS `POST
  /v1/hal-trace-events` ingress. It adds CMS trace-root adoption, immutable
  event digest/idempotency, CMS-only static CPO reads, and replayable CPO SSE;
  `/v1/hal-facts` remains untouched. CMS migration 000060 is applied and the
  CMS runtime is revision `c6f3ab5`; matching HAL migration 019 remains a
  separate counterpart deployment concern. See
  `docs/work/archive/WI-20260902-hal-trace-push-pipeline.md`.
- Completed and deployed CPO UAC authority coherence: protected CPO routes use
  their documented capabilities with active-membership/app-ID context, not a
  hard-coded ADMIN role. The slice distinguishes ordinary permission denial
  from evaluator infrastructure failure, aligns support and integrations,
  revokes only matching CPO sessions on an actual role change, preserves fresh
  SSE authorization, and verifies OpenAPI Bearer+App-ID AND semantics. Runtime
  revision `c6f3ab5` is active with migration 060, 224 OpenAPI operations, and
  verified readiness/public routing; PostgreSQL-gated lifecycle cases remain
  deferred without `TEST_DATABASE_URL`.
- CPO `chargers.operations` live-session operations: `GET /operations/live-sessions` is the
  full-snapshot SSE (initial `snapshot`, then replacement `live_sessions`
  frames) so the FE never reconstructs session state from invalidations. The
  deployed runtime combines canonical normal-session static context (nested
  customer/charger/connector, first SoC, frozen tariff/tax, and start
  criteria) with live telemetry and unchanged financial projection, while
  retaining flat display fields for compatibility. REST snapshots and both SSE
  frame types serialize this one shared projection. The explicit
  `/live-sessions/snapshot` JSON endpoint keeps recovery/keyset pagination;
  filtered event replay is advanced reconciliation only. The deployed
  customer-only correction replaces the nested-preload fallback with a bounded
  CPO-scoped charger lookup for missing customer projections. Revision
  `c6f3ab5` is active with migration 060 and 224 OpenAPI operations; no data
  repair was required.
- Completed source hardening: one-current authentication challenges are
  serialized by their identity owner and backed by partial unique indexes;
  administrative current-password changes lock before authorization; readiness
  is supplied by the current process's enabled expected-worker set rather than
  whichever durable rows happen to exist. Migration forty-six deliberately
  preserves charging migration forty-five and only repairs verified adjacent
  schema semantics. Full source checks pass; disposable PostgreSQL coverage
  remains pending an explicitly selected `TEST_DATABASE_URL`.
- Shared CMS HAL mapping/command reconciliation, fact ingress, durable
  projections, stale/offline freshness, scoped operational events, and CPO/App/
  Platform cursor/SSE consumption. Full User App charger list, hub detail,
  favorite, and single-detail projections now use one bounded live-state
  overlay, and the CPO HAL operational manual records the current capability
  and future command rules. PostgreSQL lifecycle and physical-topology
  acceptance remain pending.
- Current integration repair: preserve the committed HAL/liveops architecture
  while reconciling CPO changes, remove duplicate operational response types
  and create-path mapping delivery, align newly generated charger identities,
  and make migration 34/model tariff assignment metadata coherent. The
  serial-number HAL admission contract is now implemented in source as optional
  physical evidence; disposable PostgreSQL and hardware acceptance remain open.
- Current liveness repair: accepted HAL Heartbeats must renew durable ordered
  connection evidence; CMS reads connection freshness from a dedicated horizon,
  while meter freshness remains independent. REST recovery and realtime
  invalidation must converge on the same projected evidence.
- Tariff-domain correction is deployed in runtime revision `ebb57fb` after
  migration thirty-seven normalized legacy composite tariff rows to one target.
  CPO nested tariff CRUD fixes target scope, and User App hub price, charger
  price, and start-admission snapshots use one `USERGROUP > CHARGER > HUB`
  selector. The correction does not alter HAL/OCPP, wallet settlement, or
  session ownership.
- The commercial-tax follow-up is deployed through migration thirty-eight:
  tariff GST ownership is removed, hub GST is authoritative, and active or
  customer-visible chargers require a hub. The live contract remains at 178
  operations.
- The tariff/GST commercial correction is deployed: migration forty-two
  converts the energy enum to `kwh` without changing numeric tariff values;
  one shared pricing interpretation, Hub/GST mutation invariants, runtime GST
  defense, and the CPO frontend handoff are active. Disposable PostgreSQL
  lifecycle coverage remains pending an explicitly selected `TEST_DATABASE_URL`.
- Tariff PATCH and frozen-settlement hardening is deployed in revision
  `0ad2de7`: omitted,
  null, and value semantics are explicit for mutable units/schedule fields;
  all three tariff scopes apply and validate the resulting row through one
  shared helper; immutable GST snapshots validate their own commercial
  components without a current Hub/GST lookup. No migration is required.
- Wallet admission policy is deployed: migration forty-three backfills a blank
  settings row for every existing CPO while new CPO provisioning creates the
  same zero-default row. Each new start locks and enforces the CPO minimum and
  buffer before deriving its hold and HAL energy limit; the independent
  duration-cutoff workflow is unchanged. Customer wallet/history reads expose
  the current policy, usable balance, and threshold recharge shortfall.

Last completed slice:

- Deployed tariff PATCH nullability and frozen GST settlement hardening in
  revision `0ad2de7`; no migration was required.

Previous completed slice:

- Wallet admission policy migration forty-three and its tenant-scoped wallet
  projections are deployed and documented above.
- Tariff/GST commercial correction: corrected energy per-kWh semantics across
  tariff writes, customer price, admission, immutable snapshots, and
  settlement; protected the complete Hub/GST relationship across later
  mutations; and published the CPO frontend integration handoff.
- Hardened tariff PATCH intent and frozen settlement: `units:null` clears the
  session basis units, paired null dates clear a schedule, and malformed GST
  components in a historical snapshot fail safely without mutable GST reads.
- Completed User App consumption of committed HAL operational projections for
  every full charger response without N+1 reads, preserving compact map-only
  location payloads, and added the canonical CPO backend HAL operational
  capability manual. Full dual-service acceptance remains pending.
- Added tenant-scoped user-group member assignment with same-group idempotency,
  cross-group conflict handling, audit evidence, OpenAPI parity, and protected
  route verification. This source revision was rehosted without a new
  migration.
- Added tenant-scoped CPO hub, charger, and user-group tariff operations plus
  protected user-group CRUD, with service validation, OpenAPI parity, and
  integration coverage. This source revision was rehosted without a new
  migration.
- Split User App hub and charger opening-hour fields into distinct serialized
  contract values (`open_24_hours`, `twenty_four_seven_open_status`, and
  `hub_open_24_hours`), with opposing-value projection coverage and synchronized
  OpenAPI/frontend guidance. This source revision was rehosted without a new
  migration.
- Propagated display-safe charger metadata (`charger_name`, category/use,
  parking, and related fields) through the authenticated User App discovery,
  detail, hub, and favorite projections, with the OpenAPI and frontend handoff
  updated. This source revision was rehosted without a new migration.
- Implemented User App Razorpay wallet recharge order creation and captured
  payment verification with SDK-backed provider calls, signature and exact
  order/payment matching, idempotent wallet credit, encrypted CPO credential
  resolution, and durable provider order/payment/refund records in migration
  22. Refund execution, webhooks, settlement reconciliation, RFID, and HAL
  remain separate follow-ups.
- Implemented User App charger search/filter and bounded near-me results over
  published hubs, with safe hub/connector projections, DB-backed administrative
  status and connector total capacity, an authenticated charger-image route
  keyed by public charger ID, and explicit UNKNOWN live availability;
  implemented wallet balance and keyset-paginated wallet-history reads.
  Recharge, refund, charging-session history, RFID, and HAL remain separate
  slices.
- Added a compact User App charger-location list that reuses those published
  charger filters and pagination rules while returning only `charger_name` and
  attached-hub latitude/longitude for map markers.
- Implemented the effective customer tariff resolver and informational hub and
  charger price APIs with exact decimal projections, explicit unavailable state,
  active GST resolution, and User Tariff > charger tariff > hub tariff
  precedence.
- Corrected the tariff model from mandatory hub context plus optional composite
  fields to exactly one durable target. Migration thirty-seven backfills legacy
  rows with `usergroup > charger > hub` precedence, adds matching
  `assigned_to`/target constraints, and makes the target foreign keys CPO-safe.
  The CPO nested routes now supply that fixed target; the User App selector and
  charging snapshot reuse the same fixed precedence. This deployed slice has
  passed Go tests/vet and live migration/constraint verification; disposable
  PostgreSQL lifecycle verification remains guarded by `TEST_DATABASE_URL`.
- Implemented customer favorites over the published discovery projection,
  including bounded independent cursors, idempotent mutations, audit actions,
  unpublish-safe reads, route/OpenAPI parity, and User App documentation.
- Implemented published customer network discovery and the CPO hub publication
  switch, including migration 21, safe projections, route/OpenAPI parity, and
  User App/CPO documentation.
- Implemented customer self-service profile editing on the CPO-local customer
  account with strict fields, omitted-versus-null phone semantics, transactional
  audit evidence, and the canonical `UserView` response.
- Reconciled and deployed the tenant-scoped CPO user point lookup plus tariff
  effective dates and migration-fifteen exclusion enforcement; migration
  thirty-seven later supersedes its former mandatory-hub target representation
- The previous recovery-payload release and its hosted verification are
  complete; manual subscriptions now supersede the retired-subscription
  non-goal under ADR 0012.
- Removed the lossy OTP-only outbox wrapper so administrative and customer
  recovery enqueue the complete canonical payload with `challenge_id`; added
  database-free validation for both reset templates. Revision `d0059fe` was
  deployed without sending a live recovery email for release verification.
- Implemented safe JSON HTTP completion logging, server-generated response
  request IDs, trusted auth/error-code enrichment, loopback-only forwarding
  trust, CORS exposure, safe DEBUG lifecycle/error classification, and a strict
  content/secret exclusion contract
- Added constraint-aware `409` errors for CPO slug, GSTIN, app ID,
  administrator identity, membership, and primary-administrator collisions,
  retaining `cpo_conflict` only as an unknown-constraint fallback
- Implemented mandatory GSTIN/address registration and profile invariants,
  preserved database-authoritative normalized slug/GSTIN uniqueness, and added
  the authenticated advisory slug-availability contract; PostgreSQL execution
  remains pending a disposable `TEST_DATABASE_URL`
- Implemented enumeration-safe recovery-ID delivery for administrative and
  customer reset mail; made credential-bearing reset/welcome payloads fail
  closed; verified reset and first-admin SMTP rendering; and clarified
  new-versus-existing identity plus queued-versus-sent onboarding behavior
- Added the canonical exhaustive SuperAdmin frontend integration handoff and
  corrected current event examples/payload guidance plus the administrative
  password-recovery readiness claim
- Reconciled the contributed CPO branch into an ADMIN-only identity,
  read-only organization, hub/charger/connector, GST, and tariff surface with
  69-operation runtime/OpenAPI parity
- Verified the complete CPO dependency on Superadmin: searchable/paginated CPO
  administration, mutable business profile, reasoned lifecycle control,
  primary-admin recovery/onboarding resend, and CPO administrative-session
  revocation
- Implemented the remaining platform governance, security, mail, notification,
  announcement, overview, and status source surfaces; focused tests and full
  contract/docs verification are the active follow-up.

Last deployment milestone:

- Runtime source revision `ebb57fb` was built and rehosted after migration
  thirty-eight. The installed binary has SHA-256
  `0ea00edc15477c5d7c90c66304bbf001799a952a00fdd01f3e0723e7f6e4aa3b`, the
  live contract has 178 operations, and the service is healthy with zero
  restarts. Migration/constraint checks, Caddy validation, loopback/public
  health and readiness, Swagger, raw OpenAPI, protected tariff/customer-price
  boundaries, and the post-rehost journal scan passed. Disposable PostgreSQL
  lifecycle and full HAL/virtual-charger acceptance remain pending.
- Runtime source revision `a9528c4` was built and rehosted after migration
  thirty-six added the charger customer-visibility publication gate. The
  installed binary has SHA-256
  `09b80b12865866b84e8a690bbaa2829257a036af8b2fee5c69fb3a7808a4b60c`, the
  live contract has 178 operations, and the service is healthy with zero
  restarts. Migration/column checks, Caddy validation, loopback/public health
  and readiness, Swagger, raw OpenAPI, the unauthenticated charger-visibility
  boundary, and the post-rehost journal scan passed. Disposable PostgreSQL
  lifecycle and full HAL/virtual-charger acceptance remain pending.
- Clean source revision `172bcd4` was built and rehosted without a migration for
  User App charging-start admission hardening. The installed binary has SHA-256
  `ab53143ae0bb55d14e9256d77eb5bf3350ce1aed2c280236b41dc4ad80ea2238`, the
  live contract remains at 177 operations, and the service is healthy with zero
  restarts. Migration/table checks, Caddy validation, loopback/public health and
  readiness, Swagger, raw OpenAPI, the unauthenticated charging-start boundary,
  and the post-rehost journal scan passed. Disposable PostgreSQL lifecycle and
  full HAL/virtual-charger acceptance remain pending.
- Clean merge revision `4377383` was built and rehosted without a migration for
  state-aware GST-to-hub validation. The installed binary has SHA-256
  `769b71782f47bb93c37e063dbab4ba8af34902b80ac8fb3150c21ac61c2fc5e0`, the
  live contract remains at 177 operations, and the service is healthy with zero
  restarts. Migration/table checks, Caddy validation, loopback/public health
  and readiness, Swagger, raw OpenAPI, GST route boundaries, and the post-
  rehost journal scan passed. Disposable PostgreSQL lifecycle and full
  HAL/virtual-charger acceptance remain pending.
- Clean source revision `87b8727` was built and rehosted without a migration
  for the User App charging-history release. The installed binary has SHA-256
  `007d40cbd9eeda79392f7b1d546cc4d6e2bf336913212c6ce9f17dde4f9a6434`, the live
  contract has 177 operations, and the service is healthy with zero restarts.
  Migration/table checks, Caddy validation, loopback/public health and
  readiness, Swagger, raw OpenAPI, the unauthenticated history-route boundary,
  and the post-rehost journal scan passed. Disposable PostgreSQL lifecycle and
  full HAL/virtual-charger acceptance remain pending.
- Clean source revision `0d50c09` was built and rehosted without a migration
  after the HAL runtime GORM table-name correction. The installed binary has
  SHA-256 `e3790854e68f7a3996d50a552e2f15ef6a95f644184e10389a95d513d64b24bf`,
  the live contract remains at 176 operations, and the service is healthy with
  zero restarts. Migration/table checks, Caddy validation, loopback/public
  health and readiness, Swagger, raw OpenAPI, and the post-rehost journal scan
  passed. The disposable PostgreSQL lifecycle and full HAL/virtual-charger
  acceptance remain pending.
- Revision `3f3a952` previously introduced migration thirty-three and durable
  operational events; revisions `2e8fdb3` and `e831b32` subsequently applied
  migrations thirty-four and thirty-five.
- Revision `27c01f3` subsequently rehosted the shared bounded User App
  live-state overlay and its CPO HAL operational manual without a migration.
  Revision `2e8fdb3` then applied migration thirty-four for nullable tariff
  assignment metadata and rehosted the reconciled CPO/HAL integration.
  Revision `e831b32` subsequently applied migration thirty-five for same-CPO
  GST-to-hub assignment and rehosted the four-route CPO contract. The service
  remains healthy with zero restarts; loopback/public health, Swagger, raw
  OpenAPI, and the 176-operation contract were verified.

Next expected slice:

- Design the CMS/HAL QR-scan charging lifecycle before adding another customer
  start/stop entry point.

Blocked by:

- None

## Next Approved Work

1. Design the CMS/HAL QR-scan charging lifecycle before adding another
   customer start/stop entry point.

Deferred verification decision:

- Disposable PostgreSQL lifecycle tests are intentionally skipped for the
  foreseeable workstream. Do not treat their absence as a feature blocker or
  claim stateful verification; preserve the tests and reactivate them only by
  an explicit decision.

## Deferred Work

- Custom tenant roles and fine-grained permissions
- Per-hub staff scopes
- PostgreSQL row-level security
- Cross-CPO roaming
- Redis, NATS, and service decomposition

## Risks and Unresolved Decisions

- Reset emails queued before recovery-ID delivery was implemented cannot be
  completed and must be replaced by a fresh request after the corrected backend
  is deployed.
- CPO creation commits an encrypted welcome job but cannot guarantee later SMTP
  delivery; the SuperAdmin FE must use the primary-admin delivery status and
  reserve “sent” for `SENT`.
- Key rotation will initially require an explicit re-encryption operation before
  removing an old encryption key; automatic key rotation is deferred until a
  concrete operational requirement exists.
- SMTP availability is an operational dependency for administrative login and
  password recovery.
- CPO access is an explicit platform-superadmin activation/suspension decision;
  manual subscription records never control tenant authorization.
- HAL v1 is consumed through `integrations/ocpp-hal-boundary.md`; do not extend
  the provider contract without a separate approved contract change.
- CPO roles are source-controlled default permission bundles. Endpoint authority
  is the route's documented capability, evaluated against the current active
  membership and overrides; explicit `DENY` wins. Custom roles and hub-scoped
  delegation remain deferred.

## Verification Strategy

Run focused unit tests first, then `go test ./...`, `go vet ./...`,
`git diff --check`, and `git status --short`. Database integration tests will be
run with an explicitly selected disposable `TEST_DATABASE_URL`. The first five
migrations have been verified up, idempotently up again, and down against
disposable local PostgreSQL 17 databases. The credential boundary has
PostgreSQL integration coverage for bootstrap, platform/CPO login, refresh
reuse, recovery, mail outbox, and tenant integration secrets. The third
migration has been verified down, up, and idempotently up; its PostgreSQL
lifecycle test covers first-admin onboarding, password enforcement, activation,
app-ID rotation, identity reuse, and suspension. The fourth migration has been
verified down, up, and idempotently up; its lifecycle test covers customer
signup resend, replay rejection, identity creation/reuse, tenant isolation, and
wallet creation.

The historical fifth migration was verified previously. Migration twenty now
separates customer credentials and auth lineage from administrative users; its
static migration contract and database-free auth tests are covered, while its
full PostgreSQL lifecycle remains pending an explicit `TEST_DATABASE_URL`.

Migration six and platform operations have focused
compile/model/migration-discovery/route/OpenAPI tests. Migrations seven and
eight are retained as immutable deployment history only. Migration nine
retires their tables into `retired_commercial`; its disposable PostgreSQL 17
up/guard/data-preservation/worker-disable/down lifecycle passed.
Migration twelve restored six subscription tables with immutable published plan
snapshots. Migration thirteen returns the two dormant entitlement tables to
`retired_commercial`; its manual lifecycle test requires a disposable
`TEST_DATABASE_URL`. Platform-billing tables and automated workers remain
retired.

## Completion Criteria

The CMS is complete only when tenant boundaries, network management, HAL
integration, charging recovery, exact billing, operational verification, and
current project documentation work together end to end.
# 2026-09-22 - Rating discovery and histories (deployed)

Customer/CPO charger rating filtering and ordering, customer-owned durable
rating history, and CPO review context are implemented as read-time
projections. The service is rehosted on migration 71 with the 250-operation
contract. Runtime checks and the remaining database/physical acceptance limits
are in Git history.

## 2026-12-01 - Proposed CoW C1 foundation before Driver Run3A

Install/review C1 source on exact clean baseline `bb44ad671f78`. Verify Go, route/OpenAPI parity, disposable PG17 acceptance, then rehearsed populated PG19 migration. This foundation is non-authorizing: Plan offering and per-Subscription-period proposals only; neither current CoW grant nor subscription workflow/worker changes. Next separately ratify commercial trials, waiver/payment evidence, grace/proration, direct overrides, legacy transition and safe in-flight admission. Implement C2 actual eligibility after those decisions and reconciliation; then build Run3A Driver app identity/application against one stable CoW authorization port. No Git/VPS/DB action is implied by this plan entry.

## 2026-12-02 - CoW Driver backend order (owner)

Build the whole Driver side first, input then processing then output, then the Driver-CPO cross. Slice 1 is the Driver login plane (`000084`). Next: application lifecycle, documents (DL + EPIC or Aadhaar mandatory, PAN optional; dummy PDFs only until legal sign-off), GPS stream on duty and manual battery input, duty/mode processing with per-policy ADVISORY/ENFORCED flags (no break limits; max continuous duty 8 hours by default), outputs; then CPO invites, schedules, policies, minimal fleet, manual assignment, reviews, suspend/hold, boards and reports. No Git/VPS/DB action is implied by this plan entry.

## 2026-12-02 - Driver slice 2 and the CPO API split (owner)

Slice 2 is the Driver application lifecycle (`000085`), with no CPO invitations. From here on, CPO-actor (and sub-actor) HTTP APIs are written by the CPO API team; Driver slices ship the CPO staff machinery plus a handoff document. Next: documents (Run 3B).

## 2026-12-02 - Driver slice 3: documents (owner)

DL plus one of EPIC or Aadhaar, PAN optional; Aadhaar stores the last four digits only and the image must be masked; files encrypted on local disk; dummy files only until legal sign-off. Staff verify or reject each document; rejecting a document does not move the application, staff use request-changes. Next: GPS and battery entered by staff, then duty and mode processing.

## 2026-12-02 - Driver slice 4: roster and duty (owner)

Approving an application makes the Driver ACTIVE right away (no separate activate step). Max continuous duty defaults to 8 hours per CPO, editable 1 to 24 hours; no break limits. Staff can end a shift, suspend and reinstate. Next: GPS and battery entered by staff, then mode processing.

## 2026-12-03 - CoW slice 5: fleet and Zones (owner)

Zones are circles (center + radius) with their own GST profile from the CPO's GST profiles (same state), versioned; overlaps allowed, smallest covering Zone wins; no maps. A Unit is one van + one mobile charger + battery capacity; the charger becomes MOBILE (no hub, not customer-visible) and the HAL is unchanged. CPO staff assign a Unit to one Zone in FIXED or ROAMING mode. Next: Driver-to-Unit assignment and Unit claim at duty start, then staff-entered GPS and battery (source MANUAL_OPERATOR), then Zone pricing.

## 2026-12-03 - CoW slice 6: Unit position and battery (owner)

CPO staff type in each Unit's position and battery (source MANUAL_OPERATOR) as append-only readings; latest view with 30-minute staleness, below-20% low battery and the assigned-Zone check; fleet board. The Driver app stream (DRIVER_APP) writes the same table later. Next: Driver-to-Unit assignment, then Zone pricing.

## 2026-12-03 - CoW slice 7: Driver-to-Unit assignment (owner)

CPO staff assign one ACTIVE Driver to one ACTIVE Unit; the Driver app reads its Unit and sends that Unit's position and battery (DRIVER_APP) only while on duty. Next: Zone pricing.

## 2026-12-04 - CoW slice 8: Zone pricing and Roaming policy (owner)

Zones are priced per mode in their own `cow_*` tables (hub tariffs untouched); a mode is enabled in a Zone only when it has a price in force. Next: customer CoW availability, then the site seam and CoW Fixed charging.
