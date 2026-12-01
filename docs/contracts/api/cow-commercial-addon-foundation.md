# CoW Commercial Add-on Foundation C1 (2026-12-01)

**Status: Source package for reviewed application; NOT published, migrated or deployed.**

## Boundary and purpose

CoW is exclusively a **child add-on of an existing subscription plan version or a CPO's existing subscription period**. C1 introduces editable draft Plan offerings and versioned per-period Subscription proposals. Neither is a payment, discount, commercial approval, module enablement, or operational permission. There is **no separate CoW subscription**, no provider checkout, and no automatic renewal.

**Commercial enforcement is intentionally OFF in C1.** Existing `GET/PUT /api/v1/platform/cpos/{cpo_id}/modules/cow`, `GET /api/v1/cpo/cow/access`, `cow.Authorize`, customer CoW addresses/context, normal CMS customer charging and all existing permission logic remain unchanged. The `commercial_enforcement` field is always `false` and cannot be overridden by HTTP request. No existing CPO is grandfathered or revoked by this package. C1 therefore provides a real, inert foundation pending C2 policy approval and live-data reconciliation.

## Platform API, all under authenticated Platform-superadmin scope

| Method | Path | Contract |
| --- | --- | --- |
| GET | `/api/v1/platform/plans/{plan_id}/addons/cow` | Every version's current stored `mode`, `price_minor`, inherited `currency`, CAS `version`; missing row projects `NOT_OFFERED`, zero price and version zero |
| PUT | `/api/v1/platform/plans/{plan_id}/draft/addons/cow` | Update only the current DRAFT of an existing Plan; no draft -> 404, published terms immutable |
| GET | `/api/v1/platform/cpos/{cpo_id}/subscription/addons/cow` | Read only current parent subscription, the Plan offering and a same-period proposal, if any; no parent -> 404 |
| PUT | `/api/v1/platform/cpos/{cpo_id}/subscription/addons/cow` | Versioned current-period **proposal** attached to the actual CPO subscription, never an active grant/payment |

Sample PUT JSON for either mutation:

```json
{"mode":"PAID_ADDON","price_minor":2500,"expected_version":0,"reason":"Manual commercial review requested"}
```

`mode` is one of `NOT_OFFERED`, `INCLUDED`, `PAID_ADDON`. `price_minor` is in the existing parent Plan version currency (e.g. INR); it must be **positive for PAID_ADDON** and **zero otherwise**. Omitted `price_minor` defaults to zero for nonpaid modes. Reason is trimmed and must contain 3-500 UTF-8 bytes. `expected_version` is mandatory and nonnegative; zero matches a missing record. Each state change increments the CAS version and appends a protected event, Platform audit log and (if configured) Platform realtime event atomically. Same-state PUT with matching expected version is a no-op. Stale or concurrent edits return 409 `cow_addon_version_conflict` requiring GET, operator review, then explicit retry; no automatic last-write-wins.

GET proposal response example:

```json
{
  "cpo_id":"11111111-1111-4111-8111-111111111111",
  "subscription_id":"22222222-2222-4222-8222-222222222222",
  "plan_version_id":"33333333-3333-4333-8333-333333333333",
  "period_sequence":1,
  "period_starts_at":"2026-12-01T00:00:00Z",
  "period_ends_at":"2027-01-01T00:00:00Z",
  "subscription_status":"ACTIVE",
  "plan_offering":{"plan_version_id":"33333333-3333-4333-8333-333333333333","plan_version":1,"plan_status":"PUBLISHED","mode":"INCLUDED","price_minor":0,"currency":"INR","version":1},
  "proposal":{"id":"44444444-4444-4444-8444-444444444444","mode":"PAID_ADDON","price_minor":2500,"currency":"INR","version":1},
  "commercial_enforcement":false
}
```

When an existing Plan has only published versions, updating its base terms creates a new DRAFT whose CoW offering initially defaults to `NOT_OFFERED`; SuperAdmin must explicitly add CoW to that DRAFT before publishing.

The proposal is deliberately attached to a parent subscription's **current `current_period_sequence` and plan version**. On renewal or immediate plan change, the new parent period has no inherited proposal by default; the old one remains immutable history. No payment evidence or right to continue service is inferred. This is the safe interim rule until explicit carryover/proration/trial policy is approved.

## PostgreSQL durability

Forward migration `000083_cow_commercial_foundation` introduces: `cow_plan_addon_offerings` (unique per actual Plan version), `cow_plan_addon_offering_events`, `cow_subscription_addon_proposals` (unique per actual Subscription + period), and `cow_subscription_addon_proposal_events`. Published Plan offerings reject INSERT/UPDATE/DELETE, including direct SQL attempts to insert a child after publish. Current-period proposals validate exact parent CPO, plan version and period under a row lock, and become read-only when the parent advances. Events reject UPDATE/DELETE. Strict checks enforce modes, prices, CAS versions and reason length. No changes to base Plan/Subscription tables or existing CoW grants. Historical migrations stay untouched.

DOWN intentionally refuses to drop any of the four tables while records/events exist. If a write has occurred, preserve data and use forward correction, never an unguarded DROP to force rollback. Additive DB schema can safely remain present while the previous binary runs, but the new binary must not run against a DB missing this migration for the new endpoints.

## Explicitly deferred to C2

Manual payment/waiver attestation; external receipt proof, tax/proration/trial/grace policy; plan-versus-subscription precedence; renew/downgrade carryover; reconciliation of legacy-enabled CPOs; read-only effective-eligibility shadow evaluation; transactional enforcement on both CPO and customer CoW paths; Driver recruitment authority. No C1 API is a payment endpoint. Introducing any gate without those decisions would cause premature denial to existing users.

## Required verification before source acceptance

Run Go full tests/vet/build and docs verifier; OpenAPI parse and runtime route parity must report **273** operations (269 existing + 4 new) when the exact branch is pinned. Run focused PG17 tests on a **verified disposable** database and inspect unexpected skips; test PostgreSQL migration 83, positive/negative constraints, historical immutable child insert/update, per-period proposal binding, plan switch, renewal, concurrency, version CAS, audit events, CPO scope and genuine Run 1/2 regression tests. Perform populated PG19 migration rehearsal separately before any VPS2 deployment. This document does not certify those tests until actual outputs are observed.
