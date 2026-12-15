# CoW Fixed charging (CoW slices 11 and 11b)

A customer can charge on a CoW Unit's charger while the Unit stands in its Zone
in FIXED mode. The customer scans the QR on the Unit's charger and starts with
the normal start route. The charging site is the Zone, not a hub.

## Customer app

1. Scan the QR. Call the normal `GET /api/v1/app/chargers/{charger_id}`. A CoW
   charger answers 404 there.
2. On 404, call `GET /api/v1/app/cow/chargers/{charger_id}` (tag `App User
   CoW`). 404 `charger_not_found` means it is not a CoW charger either, or CoW
   is not available to this customer. Show "charger not found" in both cases.
3. The response has the same `can_charge`, `chargeability_reason`,
   `availability` and connector fields as a hub charger, plus `unit.code`,
   `zone` (id, name, state), `position` (latest GPS, `stale`, `inside_zone`)
   and `price` (Zone FIXED price for this customer, Zone GST).
4. Start with the normal `POST /api/v1/app/charging-sessions` (`charger_id`,
   `connector_id`, optional `limit`). Polling, stop, session, receipt and
   invoice routes are unchanged.

## When a start is allowed

All of these must hold, checked in this order. The first failure is the
`chargeability_reason`, and a start answers `409 cow_unit_not_available` with
the reason in the message:

| Reason | Rule |
|---|---|
| `UNIT_NOT_ACTIVE` | The Unit is ACTIVE (not MAINTENANCE or retired). |
| `UNIT_NOT_IN_FIXED_MODE` | The Unit is assigned to a Zone in FIXED mode. |
| `ZONE_NOT_ACTIVE` | That Zone is ACTIVE. |
| `NO_DRIVER_ASSIGNED` | A Driver is assigned to the Unit. |
| `DRIVER_NOT_ON_DUTY` | The Driver's account and roster are ACTIVE and an open duty shift has not passed its maximum end. |
| `UNIT_POSITION_MISSING` | The Unit has a GPS reading. |
| `UNIT_POSITION_STALE` | The latest reading is at most 30 minutes old. |
| `UNIT_OUTSIDE_ZONE` | The latest reading is inside the Zone circle. |

Then the usual hub rules apply in the usual order: charger ACTIVE, HAL mapping,
live connector state, Zone price (`NO_ELIGIBLE_TARIFF`, `ZONE_GST_UNAVAILABLE`
/ `409 zone_gst_unavailable`), minimum balance and affordability.

A running session is never stopped by these rules: a duty shift that ends,
maintenance or a Unit leaving the Zone only stop new starts.

## Price, tax and limits

- Price: the Zone's FIXED price sheet, the customer's group override first.
  Energy, time and per-session prices are supported.
- GST: the Zone's GST profile.
- Both are frozen on the start intent (`tariff_snapshot` with
  `source: COW_ZONE`, `tax_snapshot` with `cow_zone_id`). Everything after the
  start (holds, limits, settlement, invoice) reads the frozen snapshots.
- Limits and wallet rules are exactly the hub ones: AUTO, ENERGY, TIME and MONEY
  limits behave the same, with the same hold and the same refusals. Tested
  against a hub charger with the same price for every billing basis.
- The invoice shows "CoW Unit <code>" and "Zone <name> (lat, lon)" where a hub
  name and address would be, and the Zone state for GST.

## CPO side

- A MOBILE (in-Unit) charger can now be switched ACTIVE with the existing
  charger status route, without a hub. A hubless FIXED charger still cannot.
- When a charger leaves its Unit (retire or swap) it returns to FIXED and is
  switched INACTIVE.
- No new CPO route in slice 11. Slice 11b adds CPO machinery for the FIXED spot
  and the FIXED-duty view (below); its routes come from the CPO API workstream.

## Data

Migration `000093_cow_fixed_charging`: start intents get `charging_site_kind`
(HUB / COW_ZONE), the Unit, Zone and price sheet references, and a frozen
`service_location_snapshot`. `tariff_id` is NULL only for COW_ZONE intents and
their sessions. DOWN refuses once a COW_ZONE start or an ACTIVE hubless charger
exists.

## FIXED spot (slice 11b)

A spot is where a FIXED van stands: a point and a label (for example "Gate 2,
Park Street"). It is display only. The start gate above is unchanged: a start
still needs a fresh Driver or staff GPS reading inside the Zone.

Rules (owner, 2026-12-08):

- The Driver sets it first; CPO staff set it as backup. An **office spot
  wins**: the Driver cannot replace or clear it (`409 spot_set_by_office`)
  until staff clear it or it ends on its own. Staff may replace a Driver spot
  at any time. Every spot records who set it (`set_by` DRIVER or OFFICE).
- The point must be inside the Zone circle (`409 spot_outside_zone`). Label 3
  to 80 characters after trimming (`400 invalid_label`). Position rules are the
  telemetry ones (`400 invalid_position`, `invalid_accuracy`).
- The van must be ACTIVE (`409 unit_not_active`), in FIXED mode in a Zone
  (`409 unit_not_fixed`, `zone_not_active`) and its Driver on duty
  (`409 no_driver_assigned`, `driver_not_on_duty` for staff; for the Driver the
  usual duty errors).
- Setting is refused while the van has an unfinished session or start
  (`409 unit_busy`), for Driver and staff. Clearing is allowed while busy.
- A Driver set is also stored as a `DRIVER_APP` GPS reading
  (`cow-unit-telemetry.md`), so it counts for the start gate. A staff set is
  not a GPS reading and never changes sellability. Staff must give a `reason`
  (3 to 1000 bytes); a Driver sending `reason` gets `400 invalid_reason`.
- A re-set writes a new spot (and, for the Driver, a new reading). Every set
  and clear is kept; nothing is edited or deleted.
- **A spot ends on its own** when the duty shift ends (or passes its maximum
  end), the Zone or mode changes, the Zone is unassigned, the Driver is
  unassigned or replaced, the van goes to MAINTENANCE or is retired. This is
  worked out when the spot is read, so no CLEAR row is written; a spot that
  ended never comes back, even if the van returns to the same Zone. One
  exception: a Zone edit that leaves the point outside the circle hides the
  spot, and an edit that brings the circle back shows it again.
- **Away**: when the latest GPS reading is fresh (at most 30 minutes old) and more
  than 150 m from the spot, `away: true`. Lists then show the GPS point, not
  the spot.

### Driver app (`/api/v1/driver`, Driver bearer + `X-CPO-App-ID`)

| Route | Body | Success |
|---|---|---|
| `PUT /unit/fixed-spot` | `latitude`, `longitude`, optional `accuracy_meters`, `label` | `200 {"fixed_spot": {...}}` |
| `DELETE /unit/fixed-spot` | none | `204` (also when there was no spot) |

`GET /api/v1/driver/unit` carries `fixed_spot` (null when there is none):
`latitude`, `longitude`, `accuracy_meters`, `label`, `set_by`, `set_at`,
`away`. Show "set by office" and hide edit and clear when `set_by` is OFFICE.

**GPS rule for the Driver app:** while on duty, post
`POST /api/v1/driver/unit/telemetry` with a position at least every 30
minutes, and right after the van moves. A reading older than 30 minutes makes
the van unsellable (`UNIT_POSITION_STALE`) and drops it from the customer list.
The backend does not remind or alert.

### CPO staff machinery (routes by the CPO API workstream)

| Method | Permission | Notes |
|---|---|---|
| `SetUnitFixedSpotByStaff(ctx, p, unitID, FixedSpotRequest)` | `cow.fleet.maintenance` | `reason` required; returns `StaffFixedSpotView` `{unit_id, unit_code, spot}`; audit `COW_UNIT_FIXED_SPOT_SET` |
| `ClearUnitFixedSpotByStaff(ctx, p, unitID, FixedSpotClearRequest)` | `cow.fleet.maintenance` | `reason` required; clears a Driver or office spot; `spot: null` and no row when there was none; audit `COW_UNIT_FIXED_SPOT_CLEARED` |

The staff spot adds `set_by_driver_id`, `set_by_user_id`, `reason` and
`driver_reading_id`. Routes: `PUT /api/v1/cpo/cow/units/{unit_id}/fixed-spot`
and `POST /api/v1/cpo/cow/units/{unit_id}/fixed-spot/clear`.

## Nearby FIXED vans (customer, slice 11b)

`GET /api/v1/app/cow/fixed-units?lat=&lng=&radius_km=&limit=` (tag `App User
CoW`) lists vans the customer can start on now.

- `lat` and `lng` required (`400 invalid_latitude`, `invalid_longitude`).
  `radius_km` default 10, above 0 and at most 50 (`400 invalid_radius_km`).
  `limit` default 20, 1 to 50 (`400 invalid_limit`). CoW off for this customer
  answers `404 cow_not_available`.
- Only sellable vans: the start gate says ready, the van has a battery
  reading at most 30 minutes old, and the Zone has a FIXED price for the
  customer's group. Vans whose charger cannot take a start (offline,
  busy) are still listed with `can_charge: false` and the reason, so the app
  can show "busy" or "offline".
- Each item: `unit` (code), `zone`, `location` (`latitude`, `longitude`,
  `source` SPOT or GPS), `spot` (null or `latitude`, `longitude`, `label`,
  `away`), `last_seen_at` (latest GPS), `distance_km` (straight line from
  `lat`,`lng` to `location`), `charge` (below), `price`, `charger` (with
  `availability`, `can_charge`, `chargeability_reason` and `connectors`).
- `location` is the spot unless there is none or the van is away; then it is
  the latest GPS point. Sorted by distance, then Unit code. The response also
  echoes `radius_km`.

The QR view `GET /api/v1/app/cow/chargers/{charger_id}` gains `spot` (same
shape, null when there is none).

## Van charge (customer)

Both the nearby list and the QR view carry `charge`, the van's latest battery
reading (any source: Driver app or office). Display only: no filter on the
value, no sort, no effect on `can_charge` or starts.

- `usable_kwh`: the battery kWh minus a fixed 10% charging loss, 2 decimals
  (ADR 0018 "Spare"; the loss becomes a CPO setting with ROAMING).
- `percent`, `observed_at`, `stale` (more than 30 minutes old).
- A stale reading has `stale: true` and null `usable_kwh` and `percent`: show
  "charge not updated".
- Nearby list: a van with no battery reading, or a stale one, is not listed,
  so `charge` there is always present and fresh.
- QR view: `charge` is null when the van has no battery reading; a stale one
  is shown as above. Starting by QR is never blocked by the battery reading.

## CPO "Units on FIXED duty" view (machinery, slice 11b)

`ListFixedDutyUnits(ctx, p, FixedDutyFilter)`, permission `cow.fleet.read`.
Route: `GET /api/v1/cpo/cow/fixed-units`.

- Lists every non-retired van in FIXED mode (on duty or not, MAINTENANCE
  included), by Unit code then id.
- Each item: `unit` (id, code, status, version), `zone` (id, name, status),
  `ready` and `reason` (the start-gate codes above; null when ready), `driver`
  (id, full_name, on_duty, on_duty_since; null when none), `spot` (staff
  shape), `position` (latest GPS, stale, inside_zone), `charger` (connection
  state and each connector's live availability), `current_session` (unfinished
  session, or a start not yet a session with `id: null`).
- Filters: `zone_id`, `ready`, `reason` (one of the gate codes, else
  `400 invalid_reason_filter`), `on_duty`. `limit` 1 to 100, default 50
  (`400 invalid_limit`); `cursor` = the previous `next_cursor`
  (`400 invalid_cursor`). No time-in-mode figures (outputs slice).

## Data (slice 11b)

Migration `000096_cow_unit_fixed_spots`: append-only `cow_unit_fixed_spots`
(SET and CLEAR rows, actor DRIVER or OFFICE, the duty shift, assignment, Unit
version and Zone version at the time, the point, label and the Driver reading).
No existing table changes. DOWN drops the table.
