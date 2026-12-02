# CoW Driver applications (Run 3A slice 2)

**Status:** source candidate. Not accepted, committed, migrated or deployed until the owner says so.

A Driver (slice 1 account) fills in an application and submits it; CPO staff review it and approve, reject or ask for changes. There are **no CPO invitations** (owner, 2026-12-02): Drivers sign up themselves. This slice grants no duty, dispatch, fleet or charging authority, and APPROVED does not make a Driver operational (onboarding is Run 3C; documents are Run 3B).

## Ownership split (owner, 2026-12-02)

- **Driver routes** (`/api/v1/driver/application...`) are built and owned in `src/driverapplication/router.go`.
- **CPO staff routes are not in this slice.** `src/driverapplication` exposes the CPO staff service methods; the CPO API team adds the `/api/v1/cpo/...` handlers, OpenAPI and route tests. The staff methods authorize themselves, so a handler only decodes, calls and renders.

## State graph

| From | To | Who | Method | Reason |
|---|---|---|---|---|
| (none, or latest REJECTED/WITHDRAWN) | DRAFT | Driver | `SaveOwn` with `expected_version: 0` | - |
| DRAFT, ACTION_REQUIRED | same (fields replaced) | Driver | `SaveOwn` | - |
| DRAFT, ACTION_REQUIRED | SUBMITTED | Driver | `SubmitOwn` | - |
| DRAFT, SUBMITTED, ACTION_REQUIRED | WITHDRAWN | Driver | `WithdrawOwn` | optional |
| SUBMITTED | UNDER_REVIEW | staff, `cow.drivers.review` | `StartReview` | optional |
| UNDER_REVIEW | ACTION_REQUIRED | staff, `cow.drivers.review` | `RequestChanges` | **required**, shown to Driver |
| UNDER_REVIEW | APPROVED | staff, `cow.drivers.review` | `Approve` | optional |
| UNDER_REVIEW | REJECTED | staff, `cow.drivers.review` | `Reject` | **required**, shown to Driver |

`ONBOARDING` and `ACTIVE` exist in the status CHECK but nothing produces them yet. At most one open application per Driver account (partial unique index; open = not REJECTED/WITHDRAWN). After REJECTED or WITHDRAWN the Driver may start a new attempt (`attempt_no` + 1); APPROVED stays open.

Submission requires every field except `address.line2`, and the applicant must be 18 to 100 on the current India date. Resubmission clears the previous decision fields on the head row; history keeps them.

## Concurrency, history and audit

- Every action takes `expected_version` (0 only to create). A stale version answers `409 application_version_conflict`; concurrent reviewers get exactly one winner.
- Lock order: CPO row `FOR SHARE` (ordered against the CoW grant change), then the Driver account row (Driver actions), then the application row. CoW grant, CPO status and (staff) membership/permission are rechecked inside the transaction.
- `cow_driver_application_events` is append-only (trigger). One event per status change, carrying `actor_type` DRIVER or CPO_STAFF. Field edits bump `version` without an event.
- `audit_logs` entity `cow_driver_application`: Driver actions `COW_DRIVER_APPLICATION_CREATED/SUBMITTED/WITHDRAWN` (no `user_id`, `details.actor_driver_id`); staff actions `COW_DRIVER_APPLICATION_REVIEW_STARTED/CHANGES_REQUESTED/APPROVED/REJECTED` (`user_id` = staff).

## Driver operations (5, Driver bearer + `X-CPO-App-ID`, strict CoW gate)

| Method and path | Body | Success |
|---|---|---|
| GET `/api/v1/driver/application` | - | 200 `DriverApplication` (latest attempt) |
| PUT `/api/v1/driver/application` | `DriverApplicationSaveRequest` | 200 `DriverApplication` |
| POST `/api/v1/driver/application/submit` | `{expected_version}` | 200 `DriverApplication` |
| POST `/api/v1/driver/application/withdraw` | `{expected_version, reason?}` | 200 `DriverApplication` |
| GET `/api/v1/driver/application/history` | - | 200 `{application_id, events}` (no staff identity) |

A suspended or closed Driver account, an inactive CPO or a disabled grant answers `403 cow_driver_unavailable`.

## CPO staff service methods (for the CPO API team)

All take an `auth.Principal` from the CPO staff middleware and return `*auth.APIError` for expected failures.

| Method | Permission | Notes |
|---|---|---|
| `ListApplications(ctx, p, ListFilter)` | `cow.drivers.read` | Newest `updated_at` first; filters status[], driver_id, q; cursor paging (limit 1..100, default 25). Rows omit DOB, address, phones and emergency contact. |
| `GetApplication(ctx, p, id)` | `cow.drivers.read` | Full view plus history with `actor_user_id`. Another CPO's ID is `404`. |
| `StartReview / RequestChanges / Approve / Reject(ctx, p, id, ReasonRequest)` | `cow.drivers.review` | Return the updated staff view. |

Default roles: OWNER and ADMIN have both permissions; OPERATOR and VIEWER have `cow.drivers.read` only. Explicit DENY overrides win.

## Errors

`400 invalid_request | invalid_expected_version | invalid_application | application_incomplete | invalid_reason | invalid_status | invalid_cursor | invalid_limit | invalid_query`, `403 forbidden | cow_driver_unavailable | cpo_app_id_mismatch`, `404 application_not_found`, `409 application_version_conflict | application_not_editable | invalid_application_transition | application_version_exhausted`.

## Schema (migration 000085)

`cow_driver_applications` (versioned head, FK to `cow_driver_accounts (cpo_id, id)`, completeness/review/decision CHECKs) and `cow_driver_application_events` (append-only). The DOWN migration refuses while any application or event exists.
