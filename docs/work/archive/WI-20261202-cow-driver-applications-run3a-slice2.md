# WI-20261202: CoW Driver application lifecycle (Run 3A slice 2)

**Status:** Done. On `main` as `2c8b387`, migration `000085`; CPO review routes merged later (`9b4297b`). Live on VPS2 since 2026-12-02 (owner report). Archived 2026-12-07.

**Pinned Git base:** `d4a686d` on `main` (migration head `000084`, 289 OpenAPI operations; deployed to VPS2 2026-12-02).

## Intent

Driver fills in, submits, withdraws and resubmits an application; CPO staff review it (start review, request changes, approve, reject) with reasons, version fences, append-only history and audit.

## Decisions applied (owner, 2026-12-02)

- No CPO invitations; Drivers self-sign-up.
- CPO-actor APIs are written by the CPO API team; this slice ships the staff machinery (service methods + permissions + tests) and the Driver routes only.
- Charter state graph; ONBOARDING/ACTIVE reserved for Run 3C. No mail notifications in this slice.

## Claimed surfaces

- New `000085_cow_driver_applications` UP/DOWN; new package `src/driverapplication`.
- `src/routes/routes.go` (`RegisterDriverRoutes` gains the application service), `main.go`, `src/routes/routes_test.go`.
- OpenAPI (+5 Driver operations, 294 total), `docs/contracts/api/cow-driver-applications.md`, project docs, `scripts/verify-docs.ps1`.

## Acceptance

1. Clean base `d4a686d`; gofmt on changed files; `go vet`, `go build`, `go test ./...`.
2. Route/OpenAPI parity; `verify-docs.ps1`.
3. Disposable PostgreSQL 19 and 17: populated pre-085 upgrade, application integration tests (lifecycle, reapply, cross-CPO, DENY, CoW off, suspended account, paging/search, concurrent reviewers and creates, HTTP routes), migration DOWN guard.
4. Owner approval before push; VPS2 deploy is a separate decision.
