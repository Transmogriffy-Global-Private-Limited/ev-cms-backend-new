# CoW Fixed charging (CoW slice 11)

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
4. Start with the normal `POST /api/v1/app/charging/start` (`charger_id`,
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
| `UNIT_POSITION_STALE` | The latest reading is under 30 minutes old. |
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
- No new CPO route in this slice.

## Data

Migration `000093_cow_fixed_charging`: start intents get `charging_site_kind`
(HUB / COW_ZONE), the Unit, Zone and price sheet references, and a frozen
`service_location_snapshot`. `tariff_id` is NULL only for COW_ZONE intents and
their sessions. DOWN refuses once a COW_ZONE start or an ACTIVE hubless charger
exists.
