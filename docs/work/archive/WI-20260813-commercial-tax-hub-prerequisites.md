# WI-20260813-commercial-tax-hub-prerequisites

**Status:** Archived 2026-12-07 (main `43562c3`): shipped; PostgreSQL tests now run in CI on every push.
Owner: Codex
Collaborators: None
Started: 2026-08-13
Last updated: 2026-08-13

Development-plan reference: `docs/DEVELOPMENT_PLAN.md`
Detailed-plan reference: None
Issue/PR reference: None

## Outcome

Separate tariff commercial fields from GST, resolve active GST only through a
charger's hub, and prevent hubless chargers from being active or customer-visible.

## Scope

- Tariff model/API GST removal and forward migration.
- Customer price/start tax resolution and frozen tax snapshots.
- Charger publication/activation service and database invariants.

## Non-goals

- HAL contracts, OCPP behavior, or wallet threshold configuration.

## Claimed surfaces

- `src/models/`, `src/cpo/`, `src/customerauth/`, `db/migrations/`, contracts,
  project documentation.

## Dependencies and blockers

- Migration fails safely if deployed `tariffs.gst_id` values are non-null.

## Contract impact

- Tariff payloads no longer accept or return `gst_id`; hub GST is the tax source.

## Data and migration impact

- Adds migration 38; does not infer or copy legacy tariff GST data.

## Current state

- Core model, resolver, start snapshot, charger guard, migration, and deployment
  work is implemented. Revision `38625d9` is active with migrations through 44;
  the service has 186 operations and healthy public/local readiness.

## Verification

- Caddy, route/OpenAPI parity, focused packages, serial full tests, vet,
  migration constraints, live health/docs, and post-rehost warnings passed.
  `pwsh` and disposable `TEST_DATABASE_URL` verification remain unavailable.

## Handoff

- Preserve the frozen CMS-to-HAL boundary; full disposable lifecycle and
  topology acceptance remain pending.

## Completion

- Pending.
