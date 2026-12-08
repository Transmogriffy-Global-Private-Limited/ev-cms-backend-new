# WI-20261202: CoW Driver roster and duty (Run 3A slice 4)

**Status:** Done. On `main` as `139827c`, migration `000087`; CPO duty routes `4424963`. Live on VPS2 since 2026-12-02 (owner report). Archived 2026-12-07.

**Pinned Git base:** `39b9ee7` on `main` (migration head `000086`, 298 OpenAPI operations; deployed to VPS2 2026-12-02).

## Intent

Approved Drivers go on the CPO's roster and can start and end duty; shifts end by themselves at the CPO's max continuous duty; CPO staff can end a shift, suspend, reinstate and set the policy.

## Decisions applied (owner, 2026-12-02)

- Approving an application makes the Driver ACTIVE (no separate activate step).
- Max continuous duty default 8 h; no break limits.
- CPO-actor HTTP routes are written by the CPO API team from the slice 4 guide.

## Claimed surfaces

- New `000087_cow_driver_duty` UP/DOWN; new `src/driverduty`; `src/driverapplication/review.go` (activate on approve).
- `src/routes` (Driver routes), `main.go` (service and required worker `cow-duty-limit`).
- OpenAPI (+4 Driver operations, 302 total), `docs/contracts/api/cow-driver-duty.md`, project docs, `scripts/verify-docs.ps1`.

## Acceptance

1. Clean base `39b9ee7`; gofmt on changed files; `go vet`, `go build`, `go test ./...`.
2. Route/OpenAPI parity; `verify-docs.ps1`.
3. Disposable PostgreSQL 19 and 17: approve activates, start/end, double start, expiry (lazy and worker), suspend and reinstate, staff end, policy CAS, permissions (Viewer, DENY), cross-CPO, worker on CoW off and account hold, backfill and DOWN guard, HTTP routes.
4. Owner approval before push; VPS2 deploy (new required worker) is a separate decision.
