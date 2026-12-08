# WI-20261202: CoW Driver login plane (Run 3A slice 1)

**Status:** Done. On `main` as `d4a686d`, migration `000084`. Live on VPS2 since 2026-12-02 (owner report). Archived 2026-12-07.

**Pinned Git base:** `6b3995c` on `main` (migration head `000083`, 273 OpenAPI operations).

## Intent

Give CoW Drivers their own CPO-scoped account and session plane (email OTP signup, password + email OTP login, refresh rotation, sessions, logout, password recovery/change), gated on an ACTIVE CPO with the CoW grant enabled. First slice of the owner's order: whole Driver side (input, processing, output), then the Driver-CPO cross.

## Decisions applied (owner, 2026-12-02)

- Separate Driver app per CPO; one Driver account per CPO and email (assumed default, owner did not object).
- Email + password + email OTP, mirroring customer auth.
- Shared HAL and its CMS connectors untouched; this slice touches no charging code.
- Separate Driver tables instead of widening `auth_sessions`/`customer_auth_*`, so staff and customer auth are untouched. The plane reuses the existing token format/keys (distinct audience), OTP HMAC key, mail outbox and rate-limit table, so it adds no new credential system.

## Claimed surfaces

- New `000084_cow_driver_auth` UP/DOWN; new package `src/driverauth`.
- `src/constants/auth.go` (`AuthScopeDriver`, `ValidAccessToken`), `src/security/token.go` (Driver claim shape).
- `src/mail` catalogue, validation and semantic templates; `src/superadmin/mail.go` metrics exclusion.
- `src/routes/routes.go` (`RegisterDriverRoutes`), `main.go` wiring; tests in `db`, `src/routes`, `src/security`, `src/driverauth`.
- OpenAPI (+16 operations, 289 total), `docs/contracts/api/cow-driver-authentication.md`, project memory docs, `scripts/verify-docs.ps1`.

## Acceptance

1. Clean base `6b3995c`; gofmt on changed files; `go vet`, `go build`, `go test ./...`.
2. Route/OpenAPI parity; `verify-docs.ps1`.
3. Disposable PostgreSQL 19 and 17: migration replay, Driver integration tests (signup, login, refresh rotation/reuse, CoW disabled refusal, termination exception, cross-CPO isolation, wrong-plane tokens, OTP attempt cap, password reset revocation, concurrent login challenge), migration DOWN guard.
4. Owner approval before push; VPS2 deploy is a separate decision.
