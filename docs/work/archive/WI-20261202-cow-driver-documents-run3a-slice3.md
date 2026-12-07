# WI-20261202: CoW Driver application documents (Run 3A slice 3)

**Status:** Done. On `main` as `39b9ee7`, migration `000086`; CPO document routes merged later (`9b4297b`). Live on VPS2 since 2026-12-02 (owner report). Archived 2026-12-07.

**Pinned Git base:** `2c8b387` on `main` (migration head `000085`, 294 OpenAPI operations; deployed to VPS2 2026-12-02).

## Intent

Drivers upload their driving licence, EPIC or Aadhaar and optional PAN to the application; CPO staff view, verify or reject each document; submit and approve require the documents.

## Decisions applied (owner, 2026-12-02)

- Required: DL plus one of EPIC or Aadhaar; PAN optional.
- Aadhaar: last four digits only, masked image; never the full number.
- Files encrypted on local disk with a new key; dummy files only until legal sign-off.
- CPO-actor HTTP routes are written by the CPO API team from the slice 3 guide.

## Claimed surfaces

- New `000086_cow_driver_documents` UP/DOWN; `src/driverapplication` (docstore, documents, document routes; submit and approve rules).
- `src/config` (optional `DRIVER_DOCUMENT_*`), `main.go`, `.env.example`.
- OpenAPI (+4 Driver operations, 298 total), `docs/contracts/api/cow-driver-applications.md`, `docs/contracts/configuration.md`, project docs, `scripts/verify-docs.ps1`.

## Acceptance

1. Clean base `2c8b387`; gofmt on changed files; `go vet`, `go build`, `go test ./...`.
2. Route/OpenAPI parity; `verify-docs.ps1`.
3. Disposable PostgreSQL 19 and 17: documents lifecycle (rules, encryption at rest, replace and delete cleanup, staff review, approve gate), authorization and integrity (cross-CPO, Viewer, DENY, swapped ciphertext, DB CHECKs), HTTP multipart routes, migration DOWN guard; slice 2 tests updated for the document gate.
4. Owner approval before push; VPS2 deploy (needs the new key in `.env`) is a separate decision.
