# CoW fleet and Zones (CoW slice 5)

Status: live. Migration `000088_cow_fleet_zones`. The 23 CPO fleet and Zone routes are mounted under `/api/v1/cpo/cow` via `src/cowfleet/staff_router.go`.
Package: `src/cowfleet`. Existing package touched: `src/cpo` (hub guard for MOBILE chargers).

## Rules (owner, 2026-12-03)

- Same OCPP HAL, unchanged. A CoW mobile charger is an ordinary registered OCPP charger in `chargers`; the HAL sees nothing new.
- **Zone**: a CPO-drawn circle: center latitude/longitude, radius 0.1 to 200 km (stored in whole meters), name, Indian state, and one of the CPO's GST profiles (`gsts`). The GST profile must be active and registered in the same state. Status ACTIVE or INACTIVE. Every change bumps `version` and is kept in `cow_zone_versions` so later bookings can pin the exact Zone version.
- Zones may overlap. A point inside several ACTIVE Zones belongs to the smallest radius, then the nearest center, then the lowest id (`ZoneAt`). Straight-line (haversine) distance only; no maps provider. Two Zones of a CPO with the same center and radius, or the same name (case-insensitive), are refused.
- A Zone cannot be deactivated while live Units are assigned (`409 zone_in_use`). Activating rechecks the GST profile.
- **Service vehicle (van)**: registration number (normalized: uppercase, spaces/hyphens/dots removed, 6 to 12 letters and digits, unique per CPO among non-retired vans), make, model, optional insurance and fitness valid-until dates (views add `insurance_expired` / `fitness_expired`, judged on the IST calendar date). Status ACTIVE, MAINTENANCE (reason required) or RETIRED (terminal, reason required; frees the registration number).
- **Unit** = one van + one charger + battery capacity (kWh, above 0 to 2000, 2 decimals) + a code (`COW-01` style, unique per CPO among live Units). A van and a charger can each be in at most one live (not RETIRED) Unit (partial unique indexes plus service checks).
- Putting a charger in a Unit makes it **MOBILE** (`chargers.deployment_mode`, default FIXED). A MOBILE charger can never have a hub or be customer-visible (`chk_chargers_mobile_unassigned`), so the hub-based customer start path cannot reach it. Swapping a Unit's charger turns the old one back to FIXED; retiring a Unit does the same. Only a hubless, non-DECOMMISSIONED charger that is not tagged HUB_ONLY can be paired (`409 charger_has_hub`, `charger_decommissioned`, `charger_hub_only`, `charger_in_unit`); see `charger-usage-scope.md`.
- A van in MAINTENANCE can still be paired; a RETIRED van cannot. A van in a live Unit cannot be retired (`409 vehicle_in_unit`).
- **Unit to Zone**: an ACTIVE Unit is assigned to one ACTIVE Zone with `operating_mode` FIXED or ROAMING. Moving a Unit to MAINTENANCE keeps its Zone; assigning needs ACTIVE. Retiring clears the Zone.
- **Busy Unit** (ADR 0018 rule 2): while the Unit's charger has an unfinished charging session (a start intent that has not become a session yet, or a session in START_PENDING, ACTIVE, STOP_PENDING or RECONCILIATION_REQUIRED), or while the Unit is in an open van booking (offered to or accepted by its Driver; same code, a booking message), every Unit edit (code, van, battery, charger), Zone or mode change, Zone unassignment, the move into MAINTENANCE and retire answer `409 unit_busy` and change nothing. MAINTENANCE back to ACTIVE, Driver assignment changes and Zone edits are not blocked; an idle on-duty Driver never makes a Unit busy. A charger swap is also refused while the new charger has an unfinished session. A session stuck in RECONCILIATION_REQUIRED keeps the Unit busy until it is resolved. The Unit view shows it: `busy` is true and `allowed_actions` keeps only SET_ACTIVE (on a MAINTENANCE Unit), so an ACTIVE busy Unit lists none. Both are a snapshot read without the lock, so a write can still answer `409 unit_busy`. A RETIRED Unit is never busy. A busy new charger for a swap is not reflected (UPDATE stays listed; the swap answers `409 unit_busy`).
- Every Unit change is a row in `cow_unit_history` (CREATED, UPDATED, STATUS_CHANGED, ZONE_ASSIGNED, ZONE_UNASSIGNED, RETIRED, MODE_CHANGED) with the full snapshot and optional reason. A staff Zone or mode change is ZONE_ASSIGNED.
- **Driver mode switch** (ADR 0018 rule 3, migration `000097`): the assigned Driver on duty may switch the Unit between FIXED and ROAMING (never its Zone) through `PUT /api/v1/driver/unit/operating-mode` (see `cow-unit-telemetry.md`), unless CPO staff turned that Driver's toggle off (`cow-driver-duty.md`). Same checks as a staff mode change (ACTIVE Unit in an ACTIVE Zone, `unit_busy`, `zone_mode_not_ready`). It writes history change MODE_CHANGED and keeps `zone_assigned_at` / `zone_assigned_by_user_id`.
- **Actor of a change**: `UnitView.updated_by_user_id` and `UnitHistoryView.changed_by_user_id` name the staff user; they are null when a Driver made the change, and `updated_by_driver_id` / `changed_by_driver_id` name that Driver. Exactly one of each pair is set (DB CHECK). Every staff write sets the user id and clears the Driver id.
- Not in this slice: Driver-to-Unit assignment and Unit claim at duty start, GPS/battery entry, Zone pricing (tariffs, fees, slabs), customer or Driver reads.
- A MOBILE charger cannot be `ACTIVE` yet (existing `chargers_active_requires_hub`); the CoW start path slice will settle that.

## Tables (migration 000088)

- `chargers.deployment_mode` varchar(10) NOT NULL DEFAULT 'FIXED', CHECK FIXED/MOBILE, CHECK `chk_chargers_mobile_unassigned` (MOBILE implies no hub and not customer-visible).
- `cow_zones`: head row with `version`, creator/updater; FK `(cpo_id, gst_id)` to `gsts`; unique `(cpo_id, lower(name))` and `(cpo_id, center_latitude, center_longitude, radius_meters)`.
- `cow_zone_versions`: PK `(zone_id, version)`, change CREATED/UPDATED/ACTIVATED/DEACTIVATED, full snapshot.
- `cow_service_vehicles`: status and reason/retired CHECKs; partial unique `(cpo_id, registration_number) WHERE status <> 'RETIRED'`.
- `cow_units`: FKs `(cpo_id, vehicle_id)`, `(cpo_id, charger_id)` to `chargers`, `(cpo_id, zone_id)`; CHECKs: zone, mode, assigned-at and assigned-by all set or all null; RETIRED has no Zone; partial unique live vehicle, charger and code.
- `cow_unit_history`: PK `(unit_id, version)`, full snapshot per version.
- Migration `000097`: `cow_units.updated_by_driver_id` and `cow_unit_history.changed_by_driver_id` (FK `(cpo_id, id)` to `cow_driver_accounts`); the user-id columns became nullable; CHECKs: exactly one actor per row, and MODE_CHANGED exactly on Driver rows. DOWN refuses once any Driver row exists.

DOWN refuses once any Zone, van or Unit exists or any charger is MOBILE; otherwise it drops the tables and the column.

## Existing CPO charger routes

`PATCH /api/v1/cpo/chargers/{charger_id}` with `hub_id`, `POST /api/v1/cpo/hubs` with `charger_ids`, and `POST /api/v1/cpo/hubs/{hub_id}/chargers` answer `409 charger_mobile` for a MOBILE charger. Nothing else changes for FIXED chargers.

## CPO staff machinery (routes written by the CPO API team)

Every method takes an `auth.Principal`, checks the `cow.*` permission and the CoW grant (`cow.Authorize`), and writes recheck both inside the transaction after the CPO row lock. Another CPO's record answers the same 404 as a missing one. Writes take `expected_version` (the record's `version`, 1 or more) and answer `409 <record>_version_conflict` when stale. Lists are newest-changed first with opaque `cursor` and `limit` 1 to 100 (default 25).

| Method | Permission | Notes |
| --- | --- | --- |
| `ListZones(ctx, p, ZoneFilter)` | `cow.system.settings.read` | `status` ACTIVE/INACTIVE, `q` name |
| `GetZone(ctx, p, zoneID)` | `cow.system.settings.read` | `ZoneView` with GST rates and live `unit_count` |
| `ListZoneVersions(ctx, p, zoneID, limit, cursor)` | `cow.system.settings.read` | newest version first |
| `LookupZone(ctx, p, lat, lon)` | `cow.system.settings.read` | `{covered, zone, distance_km}`; 400 `invalid_point` |
| `CreateZone(ctx, p, ZoneRequest)` | `cow.system.settings.manage` | 400 `invalid_zone_name`, `invalid_center`, `invalid_radius`, `invalid_state`, `invalid_gst_id`; 404 `gst_profile_not_found`; 409 `gst_profile_inactive`, `gst_state_mismatch`, `zone_name_taken`, `zone_circle_taken` |
| `UpdateZone(ctx, p, zoneID, ZoneRequest)` | `cow.system.settings.manage` | full replace; same errors plus `zone_version_conflict` |
| `SetZoneStatus(ctx, p, zoneID, ZoneStatusRequest)` | `cow.system.settings.manage` | reason required to deactivate; 409 `zone_in_use`, `invalid_zone_transition` |
| `ListVehicles(ctx, p, VehicleFilter)` | `cow.fleet.read` | `status`, `q` (registration, make, model), `in_unit` |
| `GetVehicle(ctx, p, vehicleID)` | `cow.fleet.read` | includes the live `unit` (id, code) or null |
| `CreateVehicle(ctx, p, VehicleRequest)` | `cow.fleet.manage` | 409 `vehicle_registration_taken` |
| `UpdateVehicle(ctx, p, vehicleID, VehicleRequest)` | `cow.fleet.manage` | full replace; 409 `vehicle_retired` |
| `SetVehicleStatus(ctx, p, vehicleID, StatusRequest)` | `cow.fleet.maintenance` | ACTIVE or MAINTENANCE (reason required) |
| `RetireVehicle(ctx, p, vehicleID, StatusRequest)` | `cow.fleet.manage` | reason required; 409 `vehicle_in_unit` |
| `ListPairableChargers(ctx, p, q, limit, cursor)` | `cow.fleet.read` | hubless, not DECOMMISSIONED, not in a live Unit |
| `ListUnits(ctx, p, UnitFilter)` | `cow.fleet.read` | `status`, `zone_id`, `in_zone`, `operating_mode`, `q` (code or van registration) |
| `GetUnit(ctx, p, unitID)` | `cow.fleet.read` | van, charger with connectors, Zone, `busy`, `allowed_actions` |
| `ListUnitHistory(ctx, p, unitID, limit, cursor)` | `cow.fleet.read` | newest version first |
| `CreateUnit(ctx, p, UnitRequest)` | `cow.fleet.manage` | charger becomes MOBILE; 404 `vehicle_not_found`, `charger_not_found`; 409 `vehicle_retired`, `vehicle_in_unit`, `charger_has_hub`, `charger_decommissioned`, `charger_hub_only`, `charger_in_unit`, `unit_code_taken` |
| `UpdateUnit(ctx, p, unitID, UnitRequest)` | `cow.fleet.manage` | full replace incl. van/charger swap; 409 `unit_unchanged`, `unit_retired`, `unit_busy` |
| `SetUnitStatus(ctx, p, unitID, StatusRequest)` | `cow.fleet.maintenance` | ACTIVE or MAINTENANCE (reason required); keeps Zone; 409 `unit_busy` (into MAINTENANCE only) |
| `RetireUnit(ctx, p, unitID, StatusRequest)` | `cow.fleet.manage` | reason required; clears Zone; charger back to FIXED; 409 `unit_busy` |
| `AssignUnitZone(ctx, p, unitID, UnitZoneRequest)` | `cow.fleet.assign` | 404 `zone_not_found`; 409 `unit_not_active`, `zone_not_active`, `zone_mode_not_ready` (Zone not ready to sell that mode: see cow-zone-pricing.md), `unit_unchanged`, `unit_busy` |
| `UnassignUnitZone(ctx, p, unitID, StatusRequest)` | `cow.fleet.assign` | 409 `unit_not_in_zone`, `unit_busy` |

Shared, unauthorized helper for later slices: `ZoneAt(db, cpoID, lat, lon)` and `DistanceKM`.

Route helpers in the package: `ZoneIDParam`, `VehicleIDParam`, `UnitIDParam` (non-UUID answers the record's 404), `ParseZoneFilter`, `ParseVehicleFilter`, `ParseUnitFilter`, `ParsePoint`, `ParseLimit`, `DecodeJSON` (one object, 32 KiB, no unknown fields; `400 invalid_request`) and `WriteError` (CMS error envelope).

## CPO HTTP routes (`/api/v1/cpo/cow`, CPO staff bearer + `X-CPO-App-ID` + `cow.*` permission + CoW grant)

| Method & Path | Service method | Success |
| --- | --- | --- |
| `GET /zones` | `ListZones` | 200 `ZonePage` |
| `POST /zones` | `CreateZone` | 201 `ZoneView` |
| `GET /zone-lookup?latitude&longitude` | `LookupZone` | 200 `ZoneLookup` |
| `GET /zones/{zone_id}` | `GetZone` | 200 `ZoneView` |
| `PUT /zones/{zone_id}` | `UpdateZone` | 200 `ZoneView` |
| `POST /zones/{zone_id}/status` | `SetZoneStatus` | 200 `ZoneView` |
| `GET /zones/{zone_id}/versions` | `ListZoneVersions` | 200 `ZoneVersionPage` |
| `GET /vehicles` | `ListVehicles` | 200 `VehiclePage` |
| `POST /vehicles` | `CreateVehicle` | 201 `VehicleView` |
| `GET /vehicles/{vehicle_id}` | `GetVehicle` | 200 `VehicleView` |
| `PUT /vehicles/{vehicle_id}` | `UpdateVehicle` | 200 `VehicleView` |
| `POST /vehicles/{vehicle_id}/status` | `SetVehicleStatus` | 200 `VehicleView` |
| `POST /vehicles/{vehicle_id}/retire` | `RetireVehicle` | 200 `VehicleView` |
| `GET /pairable-chargers` | `ListPairableChargers` | 200 `PairableChargerPage` (optional `include_paired`, default `false`; `400 invalid_include_paired`; items carry `in_unit` and `unit`, where `unit` is `null` when the charger isn't in a Unit) |
| `GET /paired-chargers` | `ListPairedChargers` | 200 `PairableChargerPage` (only chargers currently paired in a live Unit, with `in_unit: true` and `unit` containing `zone` (`null` when the Unit has no Zone) and `vehicle` details) |
| `GET /units` | `ListUnits` | 200 `UnitPage` |
| `POST /units` | `CreateUnit` | 201 `UnitView` |
| `GET /units/{unit_id}` | `GetUnit` | 200 `UnitView` |
| `PUT /units/{unit_id}` | `UpdateUnit` | 200 `UnitView` |
| `GET /units/{unit_id}/history` | `ListUnitHistory` | 200 `UnitHistoryPage` |
| `POST /units/{unit_id}/status` | `SetUnitStatus` | 200 `UnitView` |
| `POST /units/{unit_id}/retire` | `RetireUnit` | 200 `UnitView` |
| `POST /units/{unit_id}/assign-zone` | `AssignUnitZone` | 200 `UnitView` |
| `POST /units/{unit_id}/unassign-zone` | `UnassignUnitZone` | 200 `UnitView` |

## Audit actions

`COW_ZONE_CREATED`, `COW_ZONE_UPDATED`, `COW_ZONE_ACTIVATED`, `COW_ZONE_DEACTIVATED` on `cow_zone`; `COW_VEHICLE_CREATED`, `COW_VEHICLE_UPDATED`, `COW_VEHICLE_STATUS_CHANGED`, `COW_VEHICLE_RETIRED` on `cow_service_vehicle`; `COW_UNIT_CREATED`, `COW_UNIT_UPDATED`, `COW_UNIT_STATUS_CHANGED`, `COW_UNIT_RETIRED`, `COW_UNIT_ZONE_ASSIGNED`, `COW_UNIT_ZONE_UNASSIGNED` on `cow_unit` (details carry `previous`). A Driver mode switch writes `COW_UNIT_MODE_CHANGED` on `cow_unit` with no user, `actor` DRIVER and `driver_id` in details.
