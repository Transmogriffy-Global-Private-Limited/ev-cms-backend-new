# Development Plan

What the CMS is for, what exists today, what is being built next, and the gaps
that are still open. This document describes the current state only; history
lives in Git and in `docs/work/archive/`. Exact behaviour is in
`docs/contracts/openapi/openapi.yaml` and `docs/contracts/api/`.

## Project Objective

Build a maintainable CMS that TransEV can sell to CPO organizations so each CPO
can manage its staff, customers, charging network, pricing, charging sessions,
financial operations and, optionally, Charging on Wheels (CoW), without
accessing another CPO's data.

## System Boundaries

- The CMS owns platform administration, CPO tenancy, people and access,
  commercial network data, tariffs, customer accounts, charging-session
  projections, billing, reporting and the CoW module.
- The separate Go HAL (`ocpp-hal-go-new`) owns OCPP connections, charger
  protocol state, exact OCPP transaction identifiers, raw meter communication,
  command delivery and protocol recovery.
- The services integrate through authenticated, idempotent APIs
  (`src/halclient` outbound, `POST /v1/hal-facts` inbound). They never share a
  database. CoW is built inside the CMS; its three approved HAL changes, all
  under ADR 0018 rule 23, are the re-arm of an `AMBIGUOUS` stop on charger
  reconnect, the re-send of a stop the charger rejected (follow-up 1.3b), and
  the re-send of a stop the charger accepted but kept charging through.

## Architectural Direction

- Go modular monolith on Gin, GORM and PostgreSQL (durable source of truth).
- Explicit, immutable, versioned SQL migrations (`db/migrations/`, through
  `000101`).
- Source-controlled CPO permission catalog with role defaults and auditable
  per-membership `ALLOW`/`DENY` overrides; `DENY` wins.
- Loopback-only listener by default.

## Permanent Engineering Invariants

- A CPO is a tenant organization, not a user role.
- Administrative login identity is global; app-customer and CoW Driver identity,
  credentials, profile and sessions are local to one CPO.
- Platform SuperAdmin authority is separate from CPO membership.
- CPO suspension blocks new tenant operations but never prevents completion,
  stopping, callback ingestion or billing of an already active session.
- Money uses exact decimals; billing energy is integer Wh.
- The CMS never invents or replaces a HAL-issued OCPP transaction identifier.
- CPO session reads keep CMS session identity and expose HAL/OCPP identifiers
  only as labelled protocol evidence.
- Worker status projects one current instance per logical worker; durable
  historical rows are not current health.
- Tariffs own commercial pricing only; tax comes from the charger hub's
  same-CPO GST assignment (CoW: from the Zone). A zero price or tax rate is
  configured data, never evidence of a missing tariff or GST.
- A hubless charger is provisioning-only unless it is a `MOBILE` charger paired
  into a CoW Unit.
- Charging-session invoices are downstream documents: financial finality is
  exactly `COMPLETED` plus `SETTLED`, and invoice work never mutates charger,
  HAL, wallet, payment or settlement truth.

## What Exists Today

All of the following is on `main` and live on the VPS2 development server.

| Area | Capability | Where it is described |
| --- | --- | --- |
| Platform | SuperAdmin auth, CPO provisioning, lifecycle, app ID, primary-admin recovery, platform admins, security and mail operations, announcements, overview, audit, workers, realtime | `CPO_ADMINISTRATION.md`, `AUTHENTICATION.md`, `contracts/api/administrative-http-api.md`, `contracts/realtime/platform-events.md` |
| Subscriptions | Manual plans and CPO subscription periods; lifecycle worker sends expiry warnings and marks periods `EXPIRED` (blocks only new customer starts and recharge orders) | `contracts/api/manual-subscriptions.md`, ADR 0012/0014 |
| CPO administration | Staff and permissions, organization read, hubs, chargers (with usage scope), connectors, GST, scoped temporal tariffs, user groups, settings and wallet admission policy, integrations (encrypted Razorpay), customers, analytics, ratings, support, customer block/unblock and office wallet credit/correction routes (permissions `customers.block`, `wallets.adjust`; live in the API), and 9 read-only analytics view routes (`src/cpoanalytics`, permission `analytics.read`; live in the API), and eight CSV files with a GST register and summary (same package, permission `reports.download`; live in the API), and an activity log of staff and platform actions (`src/activity`, permission `activity.read`; live in the API) | `contracts/api/administrative-http-api.md`, `guides/workflows/cpo-admin-network-configuration.md` |
| Charging | Customer start/stop through the HAL (one open session per customer account; HAL re-sends an `AMBIGUOUS` stop on reconnect and a stop the charger rejected), durable start intents, sessions, stuck-session auto-close after the CPO timeout (default 30 minutes) and manual close by customer or CPO staff, settlement (a charge above the wallet hold is debited in full; the wallet may go negative; an impossible meter reading is billed at once on a safe reading and shown to the office), a staff close remembered while the HAL does not answer, live sessions, chargeability, charger operations with durable dispatch recovery, charging trace, invoices, GST debit notes for money taken after the invoice and GST credit notes for money the office gives back (charges and van bookings), charger and connector status history (every real online/offline and OCPP status change, for uptime) | `integrations/cpo-hal-operational-capability-manual.md`, `integrations/charger-operation-recovery.md`, `contracts/realtime/operational-events.md` |
| Customer app | CPO-scoped signup/login, profile, vehicles, discovery, favourites, price display, wallet and Razorpay recharge (with a 7-day re-check of payments the app never confirmed), charging, history, invoices, debit notes and credit notes, ratings, support with the owning CPO, disputes (a ticket about one charge, van booking or wallet row), saved inbox (van booking messages, support replies and office wallet and account notices, with read marks), self-service account delete (only with the wallet at zero and nothing open; personal details erased, history and invoices kept), a clear "account blocked" answer at login | `contracts/api/administrative-http-api.md`, `guides/workflows/app-user-authentication.md`, `guides/workflows/customer-cpo-support.md` |
| CoW foundation | Module grant and permissions, saved service addresses, vehicle compatibility, commercial add-on records | `contracts/api/cow-module-entitlement.md`, `cow-customer-service-addresses.md`, `cow-customer-vehicle-compatibility.md`, `cow-commercial-addon-foundation.md` |
| CoW Drivers | Driver login and password recovery; CPO staff create Drivers, keep details and labelled documents, set active/inactive; roster and duty (worker `cow-duty-limit`, which also sends the 15-minute shift-end warning and the 30-minute stale van charge and location reminders); a Driver on duty switches their own Unit between FIXED and ROAMING unless the office turned that Driver's toggle off; Driver past van booking jobs; Driver daily work summary and the Driver's own documents (view only); Driver live stream of the Driver's own messages (push copies travel on it until phone push exists); office actions on Drivers and Units publish `driver.*` / `cow.*` messages (`src/notify`) | `contracts/api/cow-driver-authentication.md`, `cow-driver-duty.md`, `contracts/realtime/operational-events.md` |
| CoW fleet | Zones, vans, Units, Unit GPS/battery readings, Driver-to-Unit assignment, Zone pricing and Roaming policy, charger usage scope; van fleet board, Driver board and one Driver's offers (`src/cowboard`, `src/roaming/office_offers.go`; live in the API) | `contracts/api/cow-fleet-zones.md`, `cow-unit-telemetry.md`, `cow-unit-driver-assignment.md`, `cow-zone-pricing.md`, `charger-usage-scope.md` |
| CoW charging | Customer CoW availability; FIXED-mode charging through the normal start route; FIXED spot set by the Driver (CPO staff as backup), nearby FIXED vans for customers with each van's charge (vans without a battery reading from the last 30 minutes are not listed), CPO "Units on FIXED duty" view | `contracts/api/cow-customer-availability.md`, `cow-fixed-charging.md` |
| Delivery | CI on every push to `main`, `anubhab-work` and the CPO API branch (build, vet, docs, migrations, PG19/PG17 tests); VPS2 deploys only CI-green `main`; migrations rehearsed on a copy of the VPS2 database | `.github/workflows/ci.yml`, `guides/operations/dev-hosting.md` |

Split of work: CPO-actor HTTP routes (`/api/v1/cpo/...`) are written by the
CPO API developer on top of service machinery; Driver-app and customer-app
routes and all machinery are built in the main line. One-off exception
(owner, 2026-12-11): the CPO Driver create, details and document routes
(ADR 0019) were built in the main line.

## Active Work (in order)

Order rule (owner, 2026-12-07): changes to live behaviour (regression-bearing)
first, then what the next code depends on, then new features. Each step is
the smallest change that keeps existing behaviour working.

1. **CoW ROAMING** per ADR 0018 (revised 2026-12-09): road-km van list and
   quote; the customer picks a van, which gets a 2-minute offer (rules 5 to 9,
   25 to 30); wallet hold per picked van; Roaming charging, restarts and
   single-debit settlement.
   Built so far: the maps plug with the dummy provider (`src/maps`,
   `cmd/maps-provider`, migration `000102`); booking, van, hold and ROAMING
   settings tables with code defaults (migration `000103`,
   `src/cowpricing/roaming_settings.go`); an open booking makes its Unit busy
   (ADR 0018 rule 2); one on-duty check for every Driver path and one van
   eligibility check (`src/cowfleet/on_shift.go`, `roaming_eligibility.go`);
   booking-owned charges in the money paths (booking holds count in the
   money a start may use, no Hub or FIXED start while a booking is open,
   booking charges never debited or invoiced on their own; ADR 0018 rules 18
   and 24); the van booking up to the Driver's accept (`src/roaming`,
   migration `000104`, `contracts/api/cow-roaming-booking.md`): the van list
   with prices, a request to one or several vans, the Driver's accept,
   decline and give-back, free cancel, the 2-minute offer timeout and
   10-minute idle close (worker `roaming-booking-due`), booking messages on
   the customer feed and Driver stream and the accepted van's position; the
   trip and money close without charging (migration `000105`): set off,
   arrival and the no-show wait, paid cancels, no-show, "cannot charge", one
   debit and one invoice per paid booking, booking history; charging under a
   booking (migration `000106`): the code check at the van, Driver start,
   stop with a reason, finish and "cable stowed", restarts, the close after
   charging with one debit and one invoice, late readings; the office tools
   as backend services (board, assign, reassign, cancel, Driver request
   counts, problems list, ROAMING settings) and the wallet history `site`
   tag. Still to build: the CPO routes for the office tools.
   Prerequisites: maps provider pick (the real adapter; the plug, caps,
   counters and alert exist), Driver notifications (rule 31;
   `plans/cow-notifications.md`: event scope, notification core, Driver live
   stream, reminders and van charge on FIXED listings are built; phone push
   remains, after the Firebase decision).
   Scheduled arrival-window slots come in ROAMING v2; v1 must keep seams S1
   to S9 in `plans/roaming-slots.md`.
2. **CoW outputs:** CPO fleet and live Driver boards, bookings and
   reconciliation, Driver job view, schedules, mode policy, reports,
   notifications, incidents, Driver compensation reporting.
3. Customer app remaining slices (`plans/customer-app-experience.md`):
   customer access credentials (RFID/idTag) and group policy (the customer
   inbox is built, `WI-20261221-basics`).
4. SuperAdmin control plane remaining slice (`plans/superadmin-control-plane.md`):
   residue, recovery, concurrency and operational verification.

Not authorized yet: CoW C2 commercial enforcement (needs owner sign-off on
payment and waiver evidence, trials, grace, proration and legacy customers).

## Open Gaps

- Physical charger acceptance with the paired HAL is still outstanding for the
  charging lifecycle, HAL operational capabilities, typed charger operations
  and charging-trace HAL reconciliation. CMS-side behaviour is shipped and
  tested; a closed OCPP confirmation is not proof of a physical effect. The
  real-charger checks for stuck-session close and for the stop re-send after
  a rejection are not yet reported.
- A stop the charger accepts (`OCPP_ACCEPTED`) but never follows with
  `StopTransaction`: the fix (HAL re-send while the meter rises, office flag,
  billing capped at the acceptance, close of finished chargers; ADR 0018 rule
  23, `work/archive/WI-20261215-stop-accepted-charger-keeps-charging.md`) is
  live on VPS2 since 2026-12-15; real-charger checks pending.
- The VPS2 migration rehearsal has not yet run against a real pending
  migration; whether the app user can reach the rehearsal database copy on
  VPS2 is unverified (a refusal is safe).
- Physical device acceptance, real SMTP delivery and real Razorpay capture are
  verified only where an operator has run them; automated tests use fakes.

## Deferred Work

- Custom tenant roles and per-hub staff scopes
- PostgreSQL row-level security
- Cross-CPO roaming and global station discovery
- Redis, NATS and service decomposition
- Automatic encryption-key rotation (rotation today is an explicit
  re-encryption step)
- Platform invoices, payments, checkout and webhooks (needs a decision beyond
  ADR 0012)

## Risks and Constraints

- SMTP availability is an operational dependency for administrative login,
  password recovery and onboarding. CPO creation commits an encrypted welcome
  job but cannot guarantee delivery; clients show the primary-admin delivery
  status and reserve "sent" for `SENT`.
- Reset emails queued before recovery-ID delivery existed cannot be completed;
  request a new one.
- CPO access is an explicit SuperAdmin activation/suspension decision;
  subscription records never control tenant authorization.
- HAL v1 is consumed through `integrations/ocpp-hal-boundary.md`; extending it
  needs a separate approved contract change.

## Verification Strategy

Run focused tests first, then `go test ./...`, `go vet ./...`,
`./scripts/verify-docs.ps1`, the route/OpenAPI parity test and
`git diff --check`. PostgreSQL tests need a disposable `TEST_DATABASE_URL`:
`scripts/test-local-postgres.ps1` creates throwaway PG19 and PG17 clusters
locally, and CI runs the full suite on both versions with
`TZ=Asia/Kolkata`. Migration slices also prove an upgrade of a populated
database leaves existing rows unchanged and that the guarded DOWN refuses once
new data exists.

## Completion Criteria

The CMS is complete only when tenant boundaries, network management, HAL
integration, charging recovery, exact billing, CoW operations, operational
verification and current documentation work together end to end.
