# Documentation Map

This directory is the durable project memory for the EV CMS backend.

## Canonical Sources

| Need | Canonical source |
|---|---|
| Repository operating contract and safe development workflow | `../AGENTS.md` |
| Approved sequence and active work | `DEVELOPMENT_PLAN.md` |
| Active implementation ownership and handoffs | `work/active/` |
| Finished work items (history) | `work/archive/` |
| Database ownership and model mapping | `SCHEMA.md` |
| Detailed authentication API semantics | `AUTHENTICATION.md` |
| Detailed platform CPO API semantics | `CPO_ADMINISTRATION.md` |
| Client integration rules for every frontend (SuperAdmin, CPO, User App, Driver) | `guides/workflows/frontend-integration.md` |
| Complete SuperAdmin support-desk workflow and frontend contract | `guides/workflows/superadmin-support-tickets.md` |
| Customer-to-own-CPO durable support workflow | `guides/workflows/customer-cpo-support.md` |
| Manual classification of every SuperAdmin API authority/risk | `contracts/api/superadmin-permission-matrix.md` |
| Manual platform subscription semantics | `contracts/api/manual-subscriptions.md` |
| Backend engineering rules (tenancy, security, HAL boundary, checklists) | `guides/concepts/backend-engineering-rules.md` |
| Complete superadmin architecture and boundaries | `guides/concepts/superadmin-control-plane.md` |
| Platform realtime event contract | `contracts/realtime/platform-events.md` |
| CMS HAL operational event contract | `contracts/realtime/operational-events.md` |
| HTTP request-log schema and safety boundary | `contracts/internal/http-request-logging.md` |
| Manual CPO access workflow | `guides/workflows/cpo-onboarding.md` |
| Required CPO registration identity decision | `decisions/0010-required-cpo-registration-identity.md` |
| Safe HTTP request observability decision | `decisions/0011-safe-http-request-observability.md` |
| CPO organization read, admin profile, and network configuration | `guides/workflows/cpo-admin-network-configuration.md` |
| Approved customer-app experience sequence | `plans/customer-app-experience.md` |
| CoW notifications plan (Driver, customer, office; push behind one interface) | `plans/cow-notifications.md` |
| CoW ROAMING scheduled slots (v2) and the seams ROAMING v1 must keep | `plans/roaming-slots.md` |
| CPO-scoped customer-account decision | `decisions/0013-cpo-scoped-customer-accounts.md` |
| Subscription expiry customer-command admission | `decisions/0014-subscription-expiry-customer-command-admission.md` |
| CPO GSTIN, registration-state, and PIN validation | `decisions/0015-cpo-legal-identity-validation.md` |
| CoW ROAMING booking, dispatch, charging and settlement rules | `decisions/0018-cow-roaming-rules.md` |
| CoW CPO-managed Driver onboarding (no Driver signup or application) | `decisions/0019-cow-cpo-managed-driver-onboarding.md` |
| Architectural decisions | `decisions/` |
| Detailed approved plans | `plans/` |
| Learning and operational workflows | `guides/` |
| External-system boundaries | `integrations/` |
| CMS consumer of the OCPP HAL v1 contract | `integrations/ocpp-hal-boundary.md` |
| CMS charger-operation dispatch leases, crash recovery and no-replay boundary | `integrations/charger-operation-recovery.md` |
| Canonical CPO backend HAL/live-charger integration guide for safe junior and feature work | `integrations/cpo-hal-operational-capability-manual.md` |
| Stable external and internal contracts | `contracts/` |
| Machine-readable HTTP source of truth | `contracts/openapi/openapi.yaml` |
| Development VPS hosting and activation | `guides/operations/dev-hosting.md` |
| CoW CPO module grant, permission catalog and FE access contract | `contracts/api/cow-module-entitlement.md` |
| CoW customer availability (show/hide the app CoW section) | `contracts/api/cow-customer-availability.md` |
| CoW customer service addresses and snapshot input contract | `contracts/api/cow-customer-service-addresses.md` |
| CoW customer-declared EV compatibility and snapshot fields | `contracts/api/cow-customer-vehicle-compatibility.md` |
| Accepted CoW source work items | `work/archive/WI-20261126-cow-run1-entitlements.md` and `work/archive/WI-20261126-cow-run2a-service-addresses.md` |

`contracts/api/administrative-http-api.md` is the complete endpoint index and
auth/control-plane handoff, including manual CPO activation and suspension.
`guides/workflows/frontend-integration.md` holds the client rules every
frontend must follow (planes and headers, refresh, errors, idempotency, SSE).
`guides/workflows/superadmin-support-tickets.md` is the canonical detailed
SuperAdmin support-desk lifecycle, REST, recovery, privacy, and known-limits
handoff; it must be used with the OpenAPI contract and permission matrix.
`contracts/api/superadmin-permission-matrix.md` makes the current
single-gate platform authorization and per-operation frontend risk grouping
explicit.
`contracts/openapi/openapi.yaml` is the machine-readable contract
embedded into the service. The app serves it at `/openapi.yaml` and serves
self-contained Swagger UI at `/docs/` only when `API_DOCS_ENABLED=true`.

The route verification test requires every implemented business/health
method-path pair to exist in OpenAPI and rejects advertised operations absent
from Gin. No generated SDK is currently committed.

## Documentation Classes

- `guides/concepts/` explains the mental model and invariants.
- `guides/workflows/` explains complete operator and user journeys.
- `guides/troubleshooting/` starts from symptoms and gives safe checks.
- `integrations/` records ownership, credentials, failure handling, and the
  actual implementation status for every external boundary.
- `contracts/api/` records externally callable HTTP behavior.
- `contracts/internal/` records durable internal message and worker contracts.
- `contracts/realtime/` records streaming, replay, ordering, and reconnect
  contracts.
- `contracts/configuration.md` records environment configuration.
- `contracts/openapi/` owns the embedded OpenAPI source and serving adapter
  (427 operations); hosted Swagger reflects only the installed binary.

## Verification

Run from the repository root:

```powershell
.\scripts\verify-docs.ps1
go test ./...
go vet ./...
git diff --check
```

The documentation verifier checks required files, route coverage, and removed
configuration names. Go route tests parse and semantically validate OpenAPI,
compare it to runtime routes, and smoke-test `/docs/` and `/openapi.yaml`. These
checks do not prove live SMTP or future HAL behavior.

## CoW (Charging on Wheels)

All listed CoW surfaces are on `main` and live on VPS2. Finished work items are
in `work/archive/WI-2026120*`.

| Surface | Contract |
| --- | --- |
| Module grant, permission catalog, CPO access | `contracts/api/cow-module-entitlement.md` |
| Commercial add-on records (Platform-only; not payment proof) | `contracts/api/cow-commercial-addon-foundation.md`, ADR 0017 |
| Customer saved service addresses | `contracts/api/cow-customer-service-addresses.md` |
| Customer vehicle compatibility | `contracts/api/cow-customer-vehicle-compatibility.md` |
| Driver login | `contracts/api/cow-driver-authentication.md` |
| Driver onboarding by CPO staff (create, details, labelled documents, active/inactive), roster and duty | `contracts/api/cow-driver-duty.md` |
| Driver roster and duty | `contracts/api/cow-driver-duty.md` |
| Fleet: Zones, vans, Units | `contracts/api/cow-fleet-zones.md` |
| Unit position and battery | `contracts/api/cow-unit-telemetry.md` |
| Driver-to-Unit assignment | `contracts/api/cow-unit-driver-assignment.md` |
| Zone pricing and Roaming policy | `contracts/api/cow-zone-pricing.md` |
| Charger usage scope (ANY / HUB_ONLY / COW_ONLY) | `contracts/api/charger-usage-scope.md` |
| Customer CoW availability | `contracts/api/cow-customer-availability.md` |
| CoW FIXED charging | `contracts/api/cow-fixed-charging.md` |
| CoW ROAMING van booking (customer and Driver) | `contracts/api/cow-roaming-booking.md` |
