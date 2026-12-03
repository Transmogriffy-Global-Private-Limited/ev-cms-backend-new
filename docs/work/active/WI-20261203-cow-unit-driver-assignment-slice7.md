# WI-20261203 CoW slice 7: Driver-to-Unit assignment and Driver Unit readings

- Owner decision (2026-12-03): build Driver-to-Unit assignment together with the Driver app GPS/battery route; a Driver may send readings only for their assigned Unit and only on duty.
- Migration `000090_cow_unit_driver_assignments` (additive, guarded DOWN).
- `src/cowfleet/assignments.go`: assign, unassign, current Driver, Unit and Driver history; retire ends the assignment (`UNIT_RETIRED`).
- `src/driverduty/staff.go`: suspend ends the assignment (`DRIVER_SUSPENDED`).
- `src/cowfleet/driver_telemetry.go`: `GET /api/v1/driver/unit`, `POST /api/v1/driver/unit/telemetry` (OpenAPI 333 to 335).
- CPO staff routes (5) for the CPO API team: `contracts/api/cow-unit-driver-assignment.md`.
- Tests: assignment rules, permissions, tenancy, history paging, DOWN guard, Driver reads and readings, duty/suspension/unassign/retire refusals, races of readings against unassign and retire, suspend ending the assignment.
- Not in this slice: Driver-side accept/decline, schedules, automatic assignment, Driver app GPS streaming cadence, alerts.
