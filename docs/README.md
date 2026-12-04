# Documentation Map

This directory is the durable project memory for the EV CMS backend.

## Canonical Sources

| Need | Canonical source |
|---|---|
| Repository operating contract and safe development workflow | `../AGENTS.md` |
| Approved sequence and active work | `DEVELOPMENT_PLAN.md` |
| Active implementation ownership and handoffs | `work/active/` |
| Implemented and verified reality | `PROJECT_STATE.md` |
| Agent-assisted change history | `AI_CHANGELOG.md` |
| Database ownership and model mapping | `SCHEMA.md` |
| Detailed authentication API semantics | `AUTHENTICATION.md` |
| Detailed platform CPO API semantics | `CPO_ADMINISTRATION.md` |
| Complete SuperAdmin frontend integration handoff | `SUPERADMIN_FRONTEND_HANDOFF.md` |
| Complete SuperAdmin support-desk workflow and frontend contract | `guides/workflows/superadmin-support-tickets.md` |
| Customer-to-own-CPO durable support workflow | `guides/workflows/customer-cpo-support.md` |
| Complete CPO frontend integration handoff | `CPO_FRONTEND_INTEGRATION_HANDOFF.md` |
| SuperAdmin versus CPO frontend authority boundary | `SUPERADMIN_CPO_FRONTEND_BOUNDARY.md` |
| Manual classification of every SuperAdmin API authority/risk | `contracts/api/superadmin-permission-matrix.md` |
| Manual platform subscription semantics | `contracts/api/manual-subscriptions.md` |
| CPO backend AI-agent orientation and execution | `CPO_BACKEND_AGENT_HANDOFF.md` |
| CPO frontend tariff and Hub GST integration | `CPO_FRONTEND_TARIFF_GST_HANDOFF.md` |
| Complete User App frontend authentication handoff | `USERAPP_FE_HANDOFF.md` |
| Complete superadmin architecture and boundaries | `guides/concepts/superadmin-control-plane.md` |
| Platform realtime event contract | `contracts/realtime/platform-events.md` |
| CMS HAL operational event contract | `contracts/realtime/operational-events.md` |
| HTTP request-log schema and safety boundary | `contracts/internal/http-request-logging.md` |
| Manual CPO access workflow | `guides/workflows/cpo-onboarding.md` |
| Required CPO registration identity decision | `decisions/0010-required-cpo-registration-identity.md` |
| Safe HTTP request observability decision | `decisions/0011-safe-http-request-observability.md` |
| CPO organization read, admin profile, and network configuration | `guides/workflows/cpo-admin-network-configuration.md` |
| CPO live-operations frontend handoff | `CPO_OPERATIONS_LIVE_FE_HANDOFF.md` |
| CPO live-operations frontend constants | `CPO_OPERATIONS_LIVE_CONSTANTS.md` |
| Approved customer-app experience sequence | `plans/customer-app-experience.md` |
| CPO-scoped customer-account decision | `decisions/0013-cpo-scoped-customer-accounts.md` |
| Subscription expiry customer-command admission | `decisions/0014-subscription-expiry-customer-command-admission.md` |
| CPO GSTIN, registration-state, and PIN validation | `decisions/0015-cpo-legal-identity-validation.md` |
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
| CoW CPO module grant, permission catalog and FE access contract (Run 1) | `contracts/api/cow-module-entitlement.md` |
| CoW customer availability (show/hide the app CoW section) | `contracts/api/cow-customer-availability.md` |
| CoW customer service addresses and snapshot input contract (Run 2A) | `contracts/api/cow-customer-service-addresses.md` |
| CoW customer-declared EV compatibility and snapshot fields (Run 2B) | `contracts/api/cow-customer-vehicle-compatibility.md` |
| Accepted CoW source work items | `work/archive/WI-20261126-cow-run1-entitlements.md` and `work/archive/WI-20261126-cow-run2a-service-addresses.md` |
| CoW Run 2B source review and acceptance | `work/archive/WI-20261127-cow-run2b-vehicle-compatibility.md` |

`contracts/api/administrative-http-api.md` is the complete endpoint index and
auth/control-plane handoff, including manual CPO activation and suspension.
`SUPERADMIN_FRONTEND_HANDOFF.md` turns the implemented platform subset into a
screen, state-machine, TypeScript, realtime, error, security, and verification
handoff while explicitly recording blocked and unimplemented FE behavior.
`guides/workflows/superadmin-support-tickets.md` is the canonical detailed
SuperAdmin support-desk lifecycle, REST, recovery, privacy, and known-limits
handoff; it must be used with the OpenAPI contract and permission matrix.
`CPO_FRONTEND_INTEGRATION_HANDOFF.md` is the equivalent complete CPO browser
handoff; `SUPERADMIN_CPO_FRONTEND_BOUNDARY.md` prevents cross-plane client
reuse, and `contracts/api/superadmin-permission-matrix.md` makes the current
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
- `contracts/openapi/` owns the embedded OpenAPI source and serving adapter. As of local Run 2B it still contains 269 operations; hosted Swagger reflects only the installed binary.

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

## CoW commercial add-on (C1 source candidate, not deployed)

- API and invariants: [CoW commercial foundation](contracts/api/cow-commercial-addon-foundation.md)
- Decision: [ADR 0017](decisions/0017-cow-commercial-addon-only-foundation.md)
- Work ledger: [WI-20261201](work/active/WI-20261201-cow-commercial-foundation-c1.md)
- Four **planned in this source candidate** Platform-only API operations; proposals are *not* payment proof and do not change runtime authorization.

## CoW Driver login plane (Run 3A slice 1, source candidate, not deployed)

- API and invariants: [CoW Driver authentication](contracts/api/cow-driver-authentication.md)
- Work ledger: [WI-20261202](work/active/WI-20261202-cow-driver-auth-run3a-slice1.md)

## CoW Driver applications (Run 3A slice 2, source candidate, not deployed)

- API, state graph and CPO staff service methods: [CoW Driver applications](contracts/api/cow-driver-applications.md)
- Work ledger: [WI-20261202 slice 2](work/active/WI-20261202-cow-driver-applications-run3a-slice2.md)

## CoW Driver documents (Run 3A slice 3, source candidate, not deployed)

- Document rules, storage and CPO staff methods: [CoW Driver applications](contracts/api/cow-driver-applications.md#documents-slice-3)
- Work ledger: [WI-20261202 slice 3](work/active/WI-20261202-cow-driver-documents-run3a-slice3.md)

## CoW Driver roster and duty (Run 3A slice 4, source candidate, not deployed)

- Rules, tables, Driver API and CPO staff methods: [CoW Driver duty](contracts/api/cow-driver-duty.md)
- Work ledger: [WI-20261202 slice 4](work/active/WI-20261202-cow-driver-duty-run3a-slice4.md)

## CoW fleet and Zones (CoW slice 5, source candidate, not deployed)

- Rules, tables, CPO staff methods and proposed routes: [CoW fleet and Zones](contracts/api/cow-fleet-zones.md)
- Work ledger: [WI-20261203 slice 5](work/active/WI-20261203-cow-fleet-zones-slice5.md)

## CoW Unit position and battery (CoW slice 6, source candidate, not deployed)

- Rules, table, CPO staff methods and proposed routes: [CoW Unit position and battery](contracts/api/cow-unit-telemetry.md)
- Work ledger: [WI-20261203 slice 6](work/active/WI-20261203-cow-unit-telemetry-slice6.md)

## CoW Driver-to-Unit assignment (CoW slice 7, source candidate, not deployed)

- Rules, table, Driver app routes, CPO staff methods and proposed routes: [CoW Driver-to-Unit assignment](contracts/api/cow-unit-driver-assignment.md)
- Work ledger: [WI-20261203 slice 7](work/active/WI-20261203-cow-unit-driver-assignment-slice7.md)

## CoW Zone pricing and Roaming policy (CoW slice 8, source candidate, not deployed)

- Rules, tables, CPO staff methods and proposed routes: [CoW Zone pricing](contracts/api/cow-zone-pricing.md)
- Work ledger: [WI-20261204 slice 8](work/active/WI-20261204-cow-zone-pricing-slice8.md)
