# WI-20261201: CoW commercial add-on foundation C1

**Status:** Done. On `main` as `fa19844` (+ Issue clock fix `27187fd`), migration `000083`. Live on VPS2 since 2026-12-01 17:33 IST (postflight log seen 2026-12-02). Archived 2026-12-07.

**Pinned Git base:** `bb44ad671f78ddd295bce263888ad5fd70c5c34c`, `main` and `anubhab-work` verified on 2026-12-01. Scope: existing Go CMS, not standalone Django CoW.

## Intent

Provide first-class versioned commercial CoW offering/proposal records *within* existing Plan/Subscription identities without breaking existing CoW access or inventing payment policy. No new billing provider, receipt verifier, second subscription, generic feature-catalog rewrite, module entitlement change, Driver feature or HAL action.

## Claimed surfaces

- New `000083_cow_commercial_foundation` UP/DOWN.
- New `src/subscriptions/cow_addons.go`, `cow_addons_routes.go`, `cow_addons_test.go`, `cow_addons_integration_test.go`.
- Modify `src/subscriptions/router.go` route registration only; add four operations/schemas to canonical `docs/contracts/openapi/openapi.yaml`.
- Add canonical `docs/contracts/api/cow-commercial-addon-foundation.md`; update documentation index/contract/history/FE handoffs in this source slice. No modifications to `src/cow`, `src/customerauth`, `src/subscriptions/service.go`, normal charging or HAL.

## Acceptance and failure gates

1. Exact pinned clean branch and all source anchors; installer dry-run and full atomic backup restoration guarantee.
2. gofmt; test/vet/build; docs verifier; all runtime Gin vs OpenAPI parity; source Git diff and audit.
3. Disposable PostgreSQL 17 real migration replay + contract, rollback guard, immutable plan children, current-period identity, CAS, concurrent mutation and proof that old CoW run1/2 routes still work.
4. Populated PostgreSQL 19 migration rehearsal; review legacy grants; explicit human approval before commit/deploy or commercial enforcement.
5. No synthetic audit/payment claims. No live server or data touched by installer.

## Next after C1

Ratify CoW payment/trial/grace/override/proration/carryover semantics; add attestation and shadow eligibility projection; assess existing-enabled CPOs; then C2 enforcement with safe stop/reconciliation exceptions and source-wide tests. Run3A Driver identity depends on the final single CoW authorization port.
