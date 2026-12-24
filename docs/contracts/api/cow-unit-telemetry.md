# CoW Unit position and battery (CoW slice 6)

Status: live. CPO HTTP routes in `src/cowfleet/staff_router.go` (4 operations). Migration `000089_cow_unit_telemetry`.
Package: `src/cowfleet` (`telemetry.go`). No existing table or route changes.

## Rules (owner, 2026-12-02 and 2026-12-03)

- CPO staff type in a Unit's position and battery level by hand: source `MANUAL_OPERATOR`. The Driver app (source `DRIVER_APP`, recorded by a Driver account) writes the same table through `POST /api/v1/driver/unit/telemetry` since slice 7: only for the Driver's assigned Unit, only on duty; see `cow-unit-driver-assignment.md`. Since slice 11b a Driver setting a FIXED spot (`PUT /api/v1/driver/unit/fixed-spot`) also records a `DRIVER_APP` position reading with the spot's point and accuracy; see `cow-fixed-charging.md`. The Driver app must post a position at least every 30 minutes on duty.
- One **reading** = a position (latitude + longitude, optional accuracy in meters), a battery level, or both, plus an optional note (1 to 500 bytes). Readings are append-only: never edited or deleted. A correction is a newer reading.
- **Position**: latitude -90 to 90, longitude -180 to 180, rounded to 8 decimals, sent together; exactly `0,0` is refused as a typing mistake. `accuracy_meters` above 0 and at most 100000 (1 decimal), only with a position.
- **Battery**: send `battery_percent` (0 to 100) **or** `battery_kwh` (0 to the Unit's battery capacity), not both; both rounded to 2 decimals. The other value is derived from the Unit's capacity, and the capacity at that moment is stored with the reading, so a later capacity change does not rewrite history.
- **observed_at** (when the reading was true) defaults to the server time. It may be up to 24 hours in the past and at most 2 minutes ahead of the server clock, and not before the Unit was created. `recorded_at` is always the server time.
- The **latest position** and **latest battery** of a Unit are the newest readings by `observed_at` that carry them (ties: highest id). A back-dated reading goes into history but never hides a newer one.
- **Zone at the point**: when a position is recorded, the ACTIVE Zone covering it (smallest radius, then nearest center, then lowest id: the slice 5 rule) is stored with its version. Points outside every ACTIVE Zone store no Zone. The latest view also compares the latest position with the Unit's **assigned** Zone as it is now: `inside_assigned_zone` and `assigned_zone_distance_km` (straight line to the center). No maps provider.
- **Stale**: a latest position or battery older than 30 minutes (`stale: true`). **Low battery**: latest battery below 20% (`low: true`). `needs_update` is true when the position or battery is missing or stale. Both thresholds are fixed constants in this slice (`StaleAfter`, `LowBatteryPercent`) and are returned in every latest view (`stale_after_seconds`, `low_battery_percent`).
- **Charger answer**: a Driver's reading may carry `charger_working`, always with a position and a battery level (`cow-roaming-booking.md`, "Chargers that can go offline"). The staff body has no such field.
- ACTIVE and MAINTENANCE Units accept readings; RETIRED Units do not (`409 unit_retired`) but their history and latest view stay readable.
- Not in this slice: Driver app stream (added in slice 7), alerts or notifications on stale/low battery, per-CPO thresholds, customer or Driver reads, Driver-to-Unit assignment (next slice).

## Table (migration 000089)

`cow_unit_telemetry`: `id`, `cpo_id`, `unit_id` (FK `(cpo_id, unit_id)` to `cow_units`), `source` (`MANUAL_OPERATOR` needs `recorded_by_user_id`; `DRIVER_APP` needs `recorded_by_driver_id`, FK `(cpo_id, recorded_by_driver_id)` to `cow_driver_accounts`), `observed_at`, `recorded_at`, `latitude`, `longitude`, `accuracy_meters`, `zone_id` + `zone_version` (FK `(cpo_id, zone_id)` to `cow_zones` and `(zone_id, zone_version)` to `cow_zone_versions`), `battery_percent`, `battery_kwh`, `battery_capacity_kwh`, `note`.
CHECKs: a position and/or a battery; position fields all-or-none with ranges and not `0,0`; accuracy and Zone only with a position; battery fields all-or-none, percent 0 to 100, kWh 0 to capacity; `observed_at <= recorded_at + 2 minutes`; note not blank.
Indexes: `(cpo_id, unit_id, observed_at DESC, id DESC)`, plus the same partial on rows with a position and on rows with a battery (latest lookups).
DOWN refuses once any reading exists.

## CPO staff machinery (routes written by the CPO API team)

Every method takes an `auth.Principal`, checks the `cow.*` permission and the CoW grant (`cow.Authorize`); the write rechecks both inside the transaction after the CPO row lock, then takes a SHARE lock on the Unit (so a reading cannot race a retire or a capacity change). Another CPO's Unit answers the same 404 as a missing one. No new permission keys.

| Method | Permission | Notes |
| --- | --- | --- |
| `RecordUnitTelemetry(ctx, p, unitID, TelemetryRequest)` | `cow.fleet.maintenance` | returns the saved `TelemetryReadingView`; 400 `empty_reading`, `invalid_position`, `invalid_accuracy`, `invalid_battery`, `battery_above_capacity`, `invalid_observed_at`, `invalid_note`; 404 `unit_not_found`; 409 `unit_retired`, `observed_before_unit` |
| `GetUnitTelemetry(ctx, p, unitID)` | `cow.fleet.read` | `UnitTelemetryView`: latest position and battery, staleness, low battery, assigned Zone check |
| `ListUnitTelemetryHistory(ctx, p, unitID, TelemetryHistoryFilter)` | `cow.fleet.read` | newest `observed_at` first; `kind` POSITION or BATTERY; `from` (inclusive) / `to` (exclusive); 400 `invalid_kind`, `invalid_time_range`, `invalid_cursor`, `invalid_limit` |
| `ListFleetTelemetry(ctx, p, FleetTelemetryFilter)` | `cow.fleet.read` | one `UnitTelemetryView` per Unit, ordered by Unit code; `status` (default ACTIVE + MAINTENANCE), `zone_id` (assigned Zone), `needs_update`, `low_battery`, `q` (code or van registration) |

Route helpers: `UnitIDParam`, `ParseTelemetryHistoryFilter` (400 `invalid_from` / `invalid_to` for a non-RFC 3339 time), `ParseFleetTelemetryFilter` (400 `invalid_zone_id`, `invalid_needs_update`, `invalid_low_battery`), `ParseLimit`, `DecodeJSON`, `WriteError`.

Audit: `COW_UNIT_TELEMETRY_RECORDED` on entity `cow_unit` (details: `reading_id`, `source`, `observed_at`, `has_position`, `has_battery`, `zone_id`, `battery_percent`; no coordinates).

## CPO HTTP routes (`/api/v1/cpo/cow`, CPO staff bearer + `X-CPO-App-ID` + `cow.*` permission + CoW grant)

| Method & Path | Service method | Permission | Success |
| --- | --- | --- | --- |
| `POST /units/{unit_id}/telemetry` | `RecordUnitTelemetry` | `cow.fleet.maintenance` | 201 `TelemetryReadingView` (`CoWUnitTelemetryReading`) |
| `GET /units/{unit_id}/telemetry` | `GetUnitTelemetry` | `cow.fleet.read` | 200 `UnitTelemetryView` (`CPOCowUnitTelemetryView`) |
| `GET /units/{unit_id}/telemetry/history` | `ListUnitTelemetryHistory` | `cow.fleet.read` | 200 `TelemetryHistoryPage` (`CPOCowTelemetryHistoryPage`) |
| `GET /telemetry` | `ListFleetTelemetry` | `cow.fleet.read` | 200 `FleetTelemetryPage` (`CPOCowFleetTelemetryPage`) |
