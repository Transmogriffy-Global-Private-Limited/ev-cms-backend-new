# WI-20261203: CoW Unit position and battery (CoW slice 6)

**Status:** Done. On `main` as `a287ab2`, migration `000089`; CPO routes `a96b47b`. Live on VPS2 since 2026-12-03 (owner report). Archived 2026-12-07.

**Pinned Git base:** `626e2bd` on `main` (migration head `000088`, 333 OpenAPI operations; deployed to VPS2 2026-12-03).

## Intent

CPO staff type in each Unit's position and battery level (source MANUAL_OPERATOR). The CMS keeps every reading, shows the latest position and battery per Unit with staleness, low battery and the Zone check, and gives a fleet board. The same table takes the Driver app stream later.

## Decisions applied (owner, 2026-12-02 and 2026-12-03)

- GPS/battery entered by CPO staff for now (MANUAL_OPERATOR); Driver app GPS stream later, same contract.
- No maps: straight-line distance; smallest ACTIVE Zone wins.
- CPO-actor HTTP routes are written by the CPO API team from the slice 6 guide.

## Claimed surfaces

- New `000089_cow_unit_telemetry` UP/DOWN; `src/cowfleet/telemetry.go`, two parse helpers in `src/cowfleet/httputil.go`.
- No OpenAPI change (333). `docs/contracts/api/cow-unit-telemetry.md`, project docs.

## Acceptance

1. Clean base `626e2bd`; gofmt on changed files; `go vet`, `go build`, `go test ./...`.
2. Route/OpenAPI parity; `verify-docs.ps1`.
3. Disposable PostgreSQL 19 and 17: existing rows unchanged after 000089; record/latest/history/board, back-dated readings, Zone snapshot, staleness, low battery, capacity snapshot, retired Unit, permissions (Viewer, Operator, DENY), CoW off, cross-CPO, concurrent record vs retire, CHECK backstop, DOWN guard.
4. Owner approval before push; VPS2 deploy is a separate decision.
