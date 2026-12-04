# CoW Driver-to-Unit assignment and Driver Unit readings (CoW slice 7)

Status: implemented (2026-12-03). Migration `000090_cow_unit_driver_assignments`. Two Driver app operations plus five CPO staff operations (`src/cowfleet/staff_router.go`).

## Rules

- CPO staff put one Driver on one Unit. At most one live assignment per Unit and one per Driver; assigning a taken Unit answers 409 `unit_already_has_driver`, a Driver who already has a Unit answers 409 `driver_already_assigned`. Staff unassign first.
- Only an ACTIVE Driver (account ACTIVE and roster ACTIVE) can be assigned, and only to an ACTIVE Unit. A Unit moved to MAINTENANCE keeps its Driver.
- An assignment ends when staff unassign it (`UNASSIGNED`, optional reason), when the Unit is retired (`UNIT_RETIRED`, in the retire transaction), or when the Driver is suspended on the roster (`DRIVER_SUSPENDED`, in the suspend transaction). Reinstating a Driver does not restore it. Every assignment stays as history.
- Permissions: assign and unassign `cow.fleet.assign`; current Driver and history `cow.fleet.read`. No new permission keys. Audit `COW_UNIT_DRIVER_ASSIGNED` / `COW_UNIT_DRIVER_UNASSIGNED` on `cow_unit`.
- Driver app: the Driver reads their assigned Unit with its latest position and battery (no duty needed) and sends that Unit's position and battery (source `DRIVER_APP`) only while ACTIVE on the roster, on an open, unexpired duty shift, and assigned. A Driver can never send readings for another Unit. Driver readings write no audit row; the reading records the Driver.
- Lock order: CPO row (SHARE), Driver account, roster row, open duty session, Unit, assignment row. A reading cannot commit after an unassign, a Unit retire, a duty end or a suspension it raced with.

## Table

`cow_unit_driver_assignments`: `id`, `cpo_id`, `unit_id` (FK `(cpo_id, unit_id)` to `cow_units`), `driver_id` (FK `(cpo_id, driver_id)` to `cow_driver_workforce`), `assigned_at`, `assigned_by_user_id`, `note` (1 to 500 bytes), `ended_at`, `ended_by_user_id`, `end_reason` (`UNASSIGNED` needs `ended_by_user_id`; `UNIT_RETIRED`, `DRIVER_SUSPENDED`), `end_note`. Live = `ended_at IS NULL`; partial unique indexes on live `(cpo_id, unit_id)` and `(cpo_id, driver_id)`. DOWN refuses once any row exists.

## Driver app operations (built)

| Method | Path | Body | Answer | Errors |
| --- | --- | --- | --- | --- |
| GET | `/api/v1/driver/unit` | none | 200 `CoWDriverUnit` (`assignment` and `unit` null when none) | 403 `cow_driver_unavailable` |
| POST | `/api/v1/driver/unit/telemetry` | `CoWUnitTelemetryRequest` | 201 `CoWUnitTelemetryReading` | 400 validation codes; 403 `cow_driver_unavailable`; 409 `duty_not_active`, `no_unit_assigned`, `unit_retired`, `observed_before_unit` |

Both need a strict Driver session and the matching `X-CPO-App-ID`.

## CPO staff methods (`src/cowfleet/assignments.go`) and implemented routes (`src/cowfleet/staff_router.go`)

| Route | Method | Permission | Answer | Errors |
| --- | --- | --- | --- | --- |
| `POST /api/v1/cpo/cow/units/{unit_id}/driver` body `{driver_id, note?}` | `AssignUnitDriver` | `cow.fleet.assign` | 200 `UnitDriverView` | 400 `invalid_driver_id`, `invalid_note`; 404 `unit_not_found`, `driver_not_found`; 409 `unit_not_active`, `unit_retired`, `driver_not_active`, `unit_already_has_driver`, `driver_already_assigned` |
| `POST /api/v1/cpo/cow/units/{unit_id}/driver/unassign` body `{assignment_id, reason?}` | `UnassignUnitDriver` | `cow.fleet.assign` | 200 `UnitDriverView` (assignment null) | 400 `invalid_assignment_id`, `invalid_reason`; 404 `unit_not_found`; 409 `unit_has_no_driver`, `assignment_changed` |
| `GET /api/v1/cpo/cow/units/{unit_id}/driver` | `GetUnitDriver` | `cow.fleet.read` | 200 `UnitDriverView` | 404 `unit_not_found` |
| `GET /api/v1/cpo/cow/units/{unit_id}/driver/history?limit&cursor` | `ListUnitDriverHistory` | `cow.fleet.read` | 200 `AssignmentPage` newest first | 400 `invalid_limit`, `invalid_cursor`; 404 `unit_not_found` |
| `GET /api/v1/cpo/cow/drivers/{driver_id}/units/history?limit&cursor` | `ListDriverUnitHistory` | `cow.fleet.read` | 200 `AssignmentPage` | 400 as above; 404 `driver_not_found` |

All staff methods also answer 403 `forbidden` (no permission or CoW off). `driverduty.SuspendDriver` ends the Driver's assignment through `cowfleet.EndDriverAssignmentsTx`.
