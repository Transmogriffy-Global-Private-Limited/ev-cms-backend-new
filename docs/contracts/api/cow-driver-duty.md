# CoW Driver roster and duty

Status: live. Migration `000087_cow_driver_duty`. 7 Driver operations and 15 CPO staff operations (`src/driverduty/staff_router.go`, `src/driverduty/staff_onboarding_router.go`).
Package: `src/driverduty`.

## Rules (owner, 2026-12-02)

- **CPO-managed onboarding** (owner, 2026-12-11; migration `000098`): CPO staff create a Driver with `CreateDriver`, which writes the account and the roster row in one transaction. The create request picks the starting state: ACTIVE (default) or SUSPENDED (`active: false`, optional `inactive_reason`, default "Created inactive by CPO staff."). After that, active/inactive is only ever changed by hand with `SuspendDriver` / `ReinstateDriver`. Optional details live on `cow_driver_profiles` and are edited with `UpdateDriverDetails`. The new Driver signs in for the first time by setting a password through `POST /api/v1/driver/auth/password/forgot` and `/password/reset` (code and recovery ID arrive by mail; see `cow-driver-authentication.md`).
- Drivers approved through the retired application flow keep their roster row and `application_id`. The Driver application, its documents and the CPO review (start-review, request-changes, approve, reject, document verify/reject) no longer exist; nothing activates a Driver automatically.
- An ACTIVE Driver starts and ends duty from the Driver app. No break limits.
- Each shift has a latest end (`auto_end_at`) fixed at start: start + the CPO's max continuous duty (default 480 minutes, range 60 to 1440). A later policy change does not move a running shift.
- A shift past `auto_end_at` is ended as MAX_DURATION by the `cow-duty-limit` worker (every 30 s, required in `/ready` worker checks) and, lazily, by every write that touches it. Reads never show it as open.
- The worker also ends an open shift as ACCOUNT_INACTIVE when the Driver account is no longer ACTIVE, and COW_UNAVAILABLE when the CPO is no longer ACTIVE or CoW is switched off.
- CPO staff can end a shift (STAFF), suspend a Driver (ends the open shift as SUSPENDED) and reinstate. A suspended Driver can still sign in and sees `suspension_reason`.
- Platform SuperAdmin has no route in this slice.
- **Mode-switch toggle** (ADR 0018 rule 3, migration `000097`): each Driver's roster row has `mode_switch_allowed`, ON by default for every existing and new Driver. While on, the Driver on duty may switch the assigned Unit between FIXED and ROAMING (`cow-unit-driver-assignment.md`). Staff turn it off or on with a reason; turning it off blocks only future switches (the Unit keeps its mode). The value survives unassign, suspend and reinstate.

## Tables

- `cow_driver_workforce`: one row per (cpo_id, driver_id), FK to the account and, for Drivers approved through the retired application flow, to the approving application (`application_id` is null for Drivers created by CPO staff, who are then named in `activated_by_user_id`). `status` ACTIVE or SUSPENDED, `version` (expected_version fence), activation and suspension actors, suspension reason (CHECK: present exactly when SUSPENDED). Since `000097`: `mode_switch_allowed` (default true), `mode_switch_changed_at` and `mode_switch_changed_by_user_id` (both null until staff first change it).
- `cow_driver_duty_sessions`: one row per shift. `started_at`, `max_end_at` (at most 24 h after start), `ended_at`, `end_reason` (DRIVER, STAFF, MAX_DURATION, SUSPENDED, ACCOUNT_INACTIVE, COW_UNAVAILABLE), `ended_by_user_id` (STAFF and SUSPENDED only), `end_note`. At most one open shift per Driver (partial unique index).
- `cow_duty_policies`: one row per CPO once saved; `max_continuous_duty_minutes` 60 to 1440 and `version`.

DOWN refuses while any shift or policy exists, or any roster row was changed after activation. Otherwise it drops the three tables.

## Driver app operations (`/api/v1/driver`, strict Driver session + `X-CPO-App-ID`)

| Method | Path | Result | Errors |
| --- | --- | --- | --- |
| GET | `/work` | `DriverWork` | 401, 403 `cow_driver_unavailable` |
| POST | `/duty/start` (no body) | `DriverWork` | 409 `driver_not_approved`, `driver_suspended`, `duty_already_active` |
| POST | `/duty/end` (no body) | `DriverWork` | 409 `duty_not_active` |
| GET | `/duty/history?limit&cursor` | `DriverDutyPage`, newest first | 400 `invalid_limit`, `invalid_cursor` |
| GET | `/work/summary?from&to` | `DriverWorkSummary`: work per Indian calendar day | 400 `invalid_range`, `range_too_long` |
| GET | `/documents` | `DriverOwnDocuments`, newest first | 401, 403 `cow_driver_unavailable` |
| GET | `/documents/{document_id}/files/{side}` | the decrypted file as an attachment | 404 `document_not_found`, 503 `driver_documents_unavailable` |
| GET | `/realtime/stream?after_id` | SSE: the Driver's own messages, each followed by a `push` frame when it has one (`realtime/operational-events.md`); no cursor = from now | 400 `invalid_event_query`, 401, 403 `cow_driver_unavailable` |

`DriverWork.work_status` is NOT_APPROVED (no roster row: only an account left from the retired signup flow), ACTIVE or SUSPENDED; starting duty without a roster row answers `409 driver_not_approved`; `allowed_actions` is START_DUTY, END_DUTY or empty.

The daily summary (`src/driverduty/summary.go`) is the last 7 days by default and at most 31. A shift over midnight is split between its days and an open shift counts up to now (never past `auto_end_at`); a job or charge counts on the day it ended, an offer on the day it came. Jobs are the rows of `GET /api/v1/driver/roaming/jobs`; a charge is the Driver's who served its van booking, else of the Driver who had the van when it started (the same rule as the CPO's van numbers). It carries no money, because Driver pay is not decided, and no kilometres, because only quoted distances are stored.

A Driver sees every document the office stored for them, with its label, and cannot upload, replace or delete one: staff must not store anything there that the Driver may not see. `expiry_status` is `NO_EXPIRY`, `VALID`, `EXPIRING_SOON` (30 days or less left) or `EXPIRED` by the Indian date, and `days_left` goes with it. It only warns; an expired document never stops duty. Another Driver's document answers `404 document_not_found`. The uploader is never shown.

The duty-limit worker (every 30 seconds) also sends the Driver `driver.duty_ending_soon` 15 minutes before `auto_end_at` (once per shift) and, while on duty with an assigned Unit, `driver.charge_reminder` / `driver.location_reminder` when the Unit has had no battery / position reading from any source for 30 minutes (counted from the later of the last reading and the shift start), then every 30 minutes while it stays stale; the office gets `cow.unit_reading_stale` each time. A suspended Driver keeps a strict session, so the stream stays open and shows the suspension and the reinstatement.

## CPO staff service methods

All methods take an `auth.Principal`, recheck the CoW grant and the permission, and answer `404 driver_not_found` for a Driver of another CPO. Writes take `expected_version` (the roster `version`) and answer `409 driver_version_conflict` when it is stale.

| Method | Permission | Notes |
| --- | --- | --- |
| `ListRoster(ctx, principal, RosterFilter)` | `cow.drivers.read` | filter `status` (ACTIVE, SUSPENDED), `on_duty`, `q` (email or name), `limit`, `cursor`; most recently changed first |
| `GetRosterDriver(ctx, principal, driverID)` | `cow.drivers.read` | detail, open shift, 10 latest shifts, `allowed_actions` |
| `ListDriverDuty(ctx, principal, driverID, limit, cursor)` | `cow.drivers.read` | shifts with `ended_by_user_id` |
| `EndDriverDuty(ctx, principal, driverID, StaffActionRequest)` | `cow.drivers.manage` | `reason` required (3 to 1000 bytes), shown to the Driver as `end_note`; 409 `duty_not_active` |
| `SuspendDriver(...)` | `cow.drivers.suspend` | `reason` required; ends the open shift; 409 `invalid_driver_transition` if already suspended |
| `ReinstateDriver(...)` | `cow.drivers.suspend` | `reason` optional; 409 `invalid_driver_transition` if not suspended |
| `SetDriverModeSwitch(ctx, principal, driverID, ModeSwitchRequest)` | `cow.drivers.manage` | body `{expected_version, allowed, reason}`; `allowed` required (400 `invalid_allowed`), `reason` required (400 `invalid_reason`); 409 `mode_switch_unchanged` when already that value; answers `StaffDriverDetail` |
| `CreateDriver(ctx, principal, CreateDriverRequest)` | `cow.drivers.manage` | body `{email, full_name, phone?, active?, inactive_reason?, profile?}`; email is the login ID (normalized to lower case), 409 `driver_already_registered` if this CPO already has it; 400 `invalid_email`, `invalid_full_name`, `invalid_phone`, `invalid_reason` (also when `inactive_reason` is sent with `active` true), `invalid_driver_details`; no `expected_version`; answers `StaffDriverDetail` (version 1) |
| `UpdateDriverDetails(ctx, principal, driverID, UpdateDriverDetailsRequest)` | `cow.drivers.manage` | body `{expected_profile_version, full_name, phone?, profile?}`, PUT semantics (omitted details are cleared; email cannot change); `expected_profile_version` is `profile.version`, or 0 when `profile` is null; 400 `invalid_expected_profile_version`, 409 `driver_profile_version_conflict`; the same values again change nothing; works for every roster Driver; answers `StaffDriverDetail` |
| `ListDriverDocuments(ctx, principal, driverID)` | `cow.drivers.read` | labelled documents, newest first, plus `max_documents` (20); works without a document store |
| `UploadDriverDocument(ctx, principal, driverID, UploadDriverDocumentRequest)` | `cow.drivers.manage` | `label` (1 to 100 characters) and `front` file required, `back` optional; optional `doc_type` preset, `number`, `aadhaar_last4`, `expiry_date`; 400 `invalid_document`, 409 `driver_document_limit`, 503 `driver_documents_unavailable`; answers the new `DriverDocumentView` |
| `DeleteDriverDocument(ctx, principal, driverID, documentID)` | `cow.drivers.manage` | deletes the row, then its files; 404 `document_not_found` |
| `DriverDocumentFile(ctx, principal, driverID, documentID, side)` | `cow.drivers.read` | side `front` or `back`; decrypted bytes with the sniffed content type; 404 `document_not_found` |
| `GetDutyPolicy(ctx, principal)` | `cow.system.settings.read` | `is_default` true and `version` 0 until saved |
| `UpdateDutyPolicy(ctx, principal, PolicyRequest)` | `cow.system.settings.manage` | `expected_version` 0 to create; 400 `invalid_duty_policy`; 409 `duty_policy_version_conflict` |

Route helpers in the package: `DriverIDParam` (non-UUID answers `404 driver_not_found`), `ParseRosterFilter` (`status` repeatable or comma-separated, `on_duty`, `q`, `limit`, `cursor`; `400 invalid_on_duty` or `invalid_limit`), `ParseLimit`, `DecodeJSON` (one object, 32 KiB, no unknown fields; `400 invalid_request`) and `WriteError`, so errors keep the CMS envelope.

## CPO HTTP routes (`/api/v1/cpo/cow`, CPO staff bearer + `X-CPO-App-ID` + `cow.*` permission + CoW grant)

Mounted via `driverduty.RegisterCPORoutes` in `src/driverduty/staff_router.go` (create, details and document routes in `staff_onboarding_router.go`):

| Method & Path | Permission | Service Method | Request / Query | Result |
| --- | --- | --- | --- | --- |
| `GET /api/v1/cpo/cow/drivers` | `cow.drivers.read` | `ListRoster` | `status` (repeatable/CSV), `on_duty`, `q`, `limit`, `cursor` | 200 `RosterPage` |
| `POST /api/v1/cpo/cow/drivers` | `cow.drivers.manage` | `CreateDriver` | `{email, full_name, phone?, active?, inactive_reason?, profile?}` (JSON) | 201 `StaffDriverDetail` |
| `PUT /api/v1/cpo/cow/drivers/{driver_id}/details` | `cow.drivers.manage` | `UpdateDriverDetails` | `{expected_profile_version, full_name, phone?, profile?}` | 200 `StaffDriverDetail` |
| `GET /api/v1/cpo/cow/drivers/{driver_id}/documents` | `cow.drivers.read` | `ListDriverDocuments` | - | 200 `DriverDocumentsResponse` |
| `POST /api/v1/cpo/cow/drivers/{driver_id}/documents` | `cow.drivers.manage` | `UploadDriverDocument` | multipart/form-data: text `label`, `doc_type`, `number`, `aadhaar_last4`, `expiry_date`; files `front`, `back` | 201 `DriverDocumentView` |
| `DELETE /api/v1/cpo/cow/drivers/{driver_id}/documents/{document_id}` | `cow.drivers.manage` | `DeleteDriverDocument` | `document_id` UUID (`404 document_not_found` if invalid) | 204, no body |
| `GET /api/v1/cpo/cow/drivers/{driver_id}/documents/{document_id}/files/{side}` | `cow.drivers.read` | `DriverDocumentFile` | `side` `front` or `back` | 200 file bytes as an attachment |
| `GET /api/v1/cpo/cow/drivers/{driver_id}` | `cow.drivers.read` | `GetRosterDriver` | `driver_id` UUID (`404 driver_not_found` if invalid/missing) | 200 `StaffDriverDetail` |
| `GET /api/v1/cpo/cow/drivers/{driver_id}/duty` | `cow.drivers.read` | `ListDriverDuty` | `limit`, `cursor` | 200 `StaffDutyPage` |
| `POST /api/v1/cpo/cow/drivers/{driver_id}/end-duty` | `cow.drivers.manage` | `EndDriverDuty` | `{expected_version, reason}` (both required) | 200 `StaffDriverDetail` |
| `POST /api/v1/cpo/cow/drivers/{driver_id}/mode-switch` | `cow.drivers.manage` | `SetDriverModeSwitch` | `{expected_version, allowed, reason}` (all required) | 200 `StaffDriverDetail` |
| `POST /api/v1/cpo/cow/drivers/{driver_id}/suspend` | `cow.drivers.suspend` | `SuspendDriver` | `{expected_version, reason}` (both required) | 200 `StaffDriverDetail` |
| `POST /api/v1/cpo/cow/drivers/{driver_id}/reinstate` | `cow.drivers.suspend` | `ReinstateDriver` | `{expected_version, reason?}` | 200 `StaffDriverDetail` |
| `GET /api/v1/cpo/cow/duty-policy` | `cow.system.settings.read` | `GetDutyPolicy` | - | 200 `PolicyView` |
| `PUT /api/v1/cpo/cow/duty-policy` | `cow.system.settings.manage` | `UpdateDutyPolicy` | `{expected_version, max_continuous_duty_minutes}` | 200 `PolicyView` |

`RosterSummary` carries `mode_switch_allowed`; `StaffDriverDetail` also carries `mode_switch_changed_at` and `mode_switch_changed_by_user_id`, a nullable `application_id`, and `profile` (null until staff first save any detail; fields `legal_name`, `date_of_birth`, `address{line1, line2, city, state, pincode}`, `emergency_contact{name, phone}`, `driving_experience_years`, `version`, `updated_by_user_id`, `updated_at`).

Upload parsing: the body is at most 10 MiB + 64 KiB (`413 invalid_request` past that). Only the seven named parts are accepted, each at most once; text parts must not be files and are at most 512 bytes; an unknown, repeated or malformed part answers `400 invalid_request`. A file over 5 MiB answers `400 invalid_document`. Downloads carry `Content-Disposition: attachment`, `Cache-Control: no-store`, `X-Content-Type-Options: nosniff` and `Content-Security-Policy: default-src 'none'; sandbox`.

Document rules (`cow_driver_labelled_documents`): many per Driver (at most 20), added and deleted, never edited, no verify step, allowed for ACTIVE and SUSPENDED Drivers. Files: JPEG, PNG or PDF (sniffed from the bytes), 1 byte to 5 MiB each, sealed with the shared `DRIVER_DOCUMENT_*` store (`src/driverdocs`). `doc_type` is optional; with `DRIVING_LICENCE`, `EPIC` or `PAN` a sent number must match the old format (spaces, hyphens and slashes dropped, upper-cased); with `AADHAAR` the number must be empty and `aadhaar_last4` (exactly four digits) is optional; without a preset the number is free text up to 50 characters and `aadhaar_last4` is refused. `expiry_date` is optional, YYYY-MM-DD, year 1950 to 50 years ahead. Files are written before the row and removed if the transaction fails; a deleted document's files are removed after the commit (a failed removal is logged and leaves an orphan file, never a row without a file). Audit: `COW_DRIVER_DOCUMENT_UPLOADED` / `COW_DRIVER_DOCUMENT_DELETED` on entity `cow_driver_labelled_document` (details `driver_id`, `doc_type`; never the number or label).

Profile rules (same formats as the old application, none required): `date_of_birth` YYYY-MM-DD and age 18 to 100 on today's India date, `address.state` an Indian state or union territory name, `address.pincode` a 6-digit PIN not starting with 0, phones 7 to 15 digits with an optional leading `+`, `driving_experience_years` 0 to 60, text fields up to 255 bytes (city 100).

## Audit actions

`COW_DRIVER_CREATED` (details `created_active`, `profile_version` when details were given), `COW_DRIVER_DETAILS_UPDATED` (details `contact_changed`, `profile_changed`, `profile_version`), `COW_DRIVER_ACTIVATED` (older rows only, written by the retired approval), `COW_DRIVER_DUTY_STARTED`, `COW_DRIVER_DUTY_ENDED` (details carry `actor` DRIVER, CPO_STAFF or SYSTEM), `COW_DRIVER_SUSPENDED`, `COW_DRIVER_REINSTATED`, `COW_DRIVER_MODE_SWITCH_CHANGED` (details `mode_switch_allowed`, `previous_mode_switch_allowed`, `reason`) on entity `cow_driver_workforce`; `COW_DUTY_POLICY_UPDATED` on `cow_duty_policy`. The account rows written for staff carry `COW_DRIVER_ACCOUNT_CREATED` / `COW_DRIVER_ACCOUNT_UPDATED` on entity `COW_DRIVER_ACCOUNT` with the staff `user_id`.
