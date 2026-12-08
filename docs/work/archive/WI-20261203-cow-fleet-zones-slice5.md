# WI-20261203: CoW fleet and Zones (CoW slice 5)

**Status:** Done. On `main` as `7e44388`, migration `000088`; CPO fleet/Zone routes `626e2bd`. Live on VPS2 since 2026-12-03 (owner report). Archived 2026-12-07.

**Pinned Git base:** `4424963` on `main` (migration head `000087`, 310 OpenAPI operations; deployed to VPS2 2026-12-03).

## Intent

CPO staff can define Zones (circles with their own GST), register vans, pair a van and a mobile charger into a Unit, and assign the Unit to a Zone in FIXED or ROAMING mode. Prerequisite for staff-entered GPS and battery per Unit.

## Decisions applied (owner, 2026-12-02 and 2026-12-03)

- Same HAL, unchanged; CoW work is CMS-only. Zones carry their own GST; no maps (straight-line distance).
- CPO-actor HTTP routes are written by the CPO API team from the slice 5 guide.

## Claimed surfaces

- New `000088_cow_fleet_zones` UP/DOWN; new `src/cowfleet`; `src/cpo/service.go` (`charger_mobile` guard on hub assignment).
- OpenAPI: three 409 descriptions extended, no new operations (310). `docs/contracts/api/cow-fleet-zones.md`, project docs.

## Acceptance

1. Clean base `4424963`; gofmt on changed files; `go vet`, `go build`, `go test ./...`.
2. Route/OpenAPI parity; `verify-docs.ps1`.
3. Disposable PostgreSQL 19 and 17: existing rows unchanged after 000088, every existing charger FIXED; Zone CRUD, versions, GST state rules, lookup; vans; Units pairing, swap, Zone assignment, retire, history; concurrent pairing; permissions (Viewer, Operator, DENY), CoW off, cross-CPO; hub guard and CHECK backstop; DOWN guard.
4. Owner approval before push; VPS2 deploy is a separate decision.
