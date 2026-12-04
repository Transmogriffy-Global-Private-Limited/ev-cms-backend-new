# CoW Zone pricing and Roaming policy (CoW slice 8)

Status: source candidate. Migration `000091_cow_zone_pricing`. CPO staff
machinery in `src/cowpricing`. No route is mounted by this slice; the CPO
staff routes below are written by the CPO API team. OpenAPI is unchanged by
this slice.

## Rules

- **Own tables.** Zone prices live only in `cow_*` tables. The existing
  `tariffs` table, its temporal resolver and the hub/charger/user-group tariff
  routes are untouched; hub charging prices exactly as before.
- **Price sheet** = one Zone + one channel: `FIXED` (walk-up at a parked
  Unit) or `ROAMING` (a booked visit). A Zone can have both. The Zone default
  sheet (`user_group_id` null) is required for a channel to be sold; a
  customer-group override sheet replaces only the price per unit for that
  group. A group override needs the Zone default of that channel first
  (`409 default_price_sheet_required`).
- **Price versions** are immutable. Each has `effective_from` (omitted = now,
  at most 366 days ahead, never in the past; up to 2 minutes behind the
  server clock counts as now). The version in force at time T has the latest
  `effective_from <= T`; a tie goes to the highest `price_version`. To fix a
  scheduled version publish another with the same `effective_from`.
- **Price shapes** match the existing charging tariffs: `energy` (unit
  `kwh`), `time` (`minutes`), `sessions` (no unit); `tariff_type` is always
  `fixed`, currency `INR`, `price_per_unit` 0 to 10000 with 4 decimals.
  **ROAMING is per kWh only** (`400 roaming_price_type_energy_only`).
- **ROAMING Zone default** also carries `transport_fee` and `visit_fee`
  (together F) and 1 to 20 **distance slabs**: straight-line km bands
  `[from_km, to_km)` from 0 with no gaps, each with `minimum_charge` (M).
  Only the last band may leave `to_km` null ("and beyond"); a distance past a
  bounded last band is not served. Fees and slabs are refused on FIXED sheets
  and group overrides. Amounts are 0 to 100000 with 2 decimals; km have at
  most 3 decimals. **Every amount is typed in by the CPO** (a ₹0 first slab is
  allowed); nothing has a default.
- **GST comes from the Zone's GST profile**, never from the customer's
  address. It must be the CPO's, active, in the Zone's state, with same-state
  rates (SGST + CGST, IGST 0), the same rule as hub GST.
- **Status.** The Zone default sheet is always `ACTIVE`. A group override can
  be switched `INACTIVE` (reason required) and back; while inactive the Zone
  default price applies.
- **Roaming policy**: one CPO-wide policy (always ACTIVE) plus an optional
  per-Zone override that wins while ACTIVE. Fields, all required, no
  defaults: `no_show_wait_minutes` (1 to 240), `arrival_geofence_meters`
  (25 to 5000), `safety_buffer_amount` (B, 0 to 100000),
  `en_route_cancel_charges_visit_fees` and `no_show_charges_visit_fees`
  (true/false). Changes apply immediately; every version is kept.
- **A mode is enabled in a Zone only when it is ready**: Zone ACTIVE, Zone
  GST usable, a Zone default price in force for that channel, and for
  ROAMING an effective Roaming policy. Later slices (CoW Fixed charging,
  quote, booking) refuse to sell a mode that is not ready. Assigning a Unit to
  a Zone in a mode is not blocked by pricing.
- Every write checks the permission and CoW grant, takes the CPO row SHARE
  lock, the Zone SHARE lock, then the sheet/policy row lock, uses
  `expected_version` compare-and-swap and writes an audit row.

## Tables (migration 000091)

| Table | Holds |
| --- | --- |
| `cow_zone_price_sheets` | head row per (Zone, channel, group or default): status, `version` (CAS), `latest_price_version` |
| `cow_zone_price_versions` | immutable price versions: `effective_from`, shape, `price_per_unit`, fees (ROAMING default only) |
| `cow_zone_price_slabs` | slabs of a ROAMING default version: `from_meters`, `to_meters`, `minimum_charge` |
| `cow_roaming_policies` | CPO-wide (`zone_id` null) or Zone override; `version` (CAS) |
| `cow_roaming_policy_versions` | every saved policy version |

CHECKs enforce: ROAMING energy-only, fees only on ROAMING defaults, default
sheets and the CPO policy always ACTIVE, slab band shape. DOWN refuses once
any sheet or policy exists.

## Staff machinery (`src/cowpricing`)

| Method | Permission | Result |
| --- | --- | --- |
| `ListZonePriceSheets(zoneID, PriceSheetFilter{Channel, Status})` | `cow.pricing.read` | `[]PriceSheetView` (FIXED default, FIXED overrides, ROAMING default, ROAMING overrides) |
| `CreatePriceSheet(zoneID, CreatePriceSheetRequest)` | `cow.pricing.manage` | `PriceSheetView` |
| `GetPriceSheet(sheetID)` | `cow.pricing.read` | `PriceSheetView` |
| `PublishPriceVersion(sheetID, PublishPriceVersionRequest)` | `cow.pricing.manage` | `PriceSheetView` |
| `ListPriceVersions(sheetID, limit, cursor)` | `cow.pricing.read` | `PriceVersionPage` (newest first) |
| `SetPriceSheetStatus(sheetID, PriceSheetStatusRequest)` | `cow.pricing.manage` | `PriceSheetView` |
| `GetZoneReadiness(zoneID)` | `cow.pricing.read` | `ZoneReadiness` |
| `GetCPORoamingPolicy()` | `cow.system.settings.read` | `RoamingPolicyView` |
| `PutCPORoamingPolicy(RoamingPolicyRequest)` | `cow.system.settings.manage` | `RoamingPolicyView` |
| `GetZoneRoamingPolicy(zoneID)` | `cow.system.settings.read` | `ZoneRoamingPolicyView` |
| `PutZoneRoamingPolicy(zoneID, RoamingPolicyRequest)` | `cow.system.settings.manage` | `RoamingPolicyView` |
| `SetZoneRoamingPolicyStatus(zoneID, RoamingPolicyStatusRequest)` | `cow.system.settings.manage` | `RoamingPolicyView` |
| `ListRoamingPolicyVersions(policyID, limit, cursor)` | `cow.system.settings.read` | `RoamingPolicyVersionPage` |

Internal entry points for later slices (no permission check):
`ResolveZonePrice(db, cpoID, zoneID, channel, userGroupID, at)` returns the
price, fees, slabs, Zone GST and every pinned version (or a reason:
`zone_not_found`, `zone_inactive`, `zone_gst_unavailable`, `price_missing`);
`ResolvedZonePrice.SlabFor(km)`, `VisitFees()`;
`ResolveRoamingPolicy(db, cpoID, zoneID)`; `ZoneReadinessAt(db, cpoID, zoneID, at)`.

Route helpers: `cowpricing.DecodeJSON`, `ZoneIDParam`, `SheetIDParam`,
`PolicyIDParam`, `ParseLimit`, `ParsePriceSheetFilter`, `WriteError`.

## Proposed CPO staff routes (CPO API team)

Base `/api/v1/cpo/cow`, CPO bearer + `X-CPO-App-ID`, `NoStore`.

| Method and path | Service call | Success |
| --- | --- | --- |
| `GET /zones/{zone_id}/price-sheets` | `ListZonePriceSheets` | 200 `{"items":[...]}` |
| `POST /zones/{zone_id}/price-sheets` | `CreatePriceSheet` | 201 sheet |
| `GET /zones/{zone_id}/pricing-readiness` | `GetZoneReadiness` | 200 |
| `GET /price-sheets/{sheet_id}` | `GetPriceSheet` | 200 |
| `POST /price-sheets/{sheet_id}/versions` | `PublishPriceVersion` | 201 sheet |
| `GET /price-sheets/{sheet_id}/versions` | `ListPriceVersions` | 200 page |
| `POST /price-sheets/{sheet_id}/status` | `SetPriceSheetStatus` | 200 sheet |
| `GET /roaming-policy` | `GetCPORoamingPolicy` | 200 |
| `PUT /roaming-policy` | `PutCPORoamingPolicy` | 200 |
| `GET /zones/{zone_id}/roaming-policy` | `GetZoneRoamingPolicy` | 200 |
| `PUT /zones/{zone_id}/roaming-policy` | `PutZoneRoamingPolicy` | 200 |
| `POST /zones/{zone_id}/roaming-policy/status` | `SetZoneRoamingPolicyStatus` | 200 |
| `GET /roaming-policies/{policy_id}/versions` | `ListRoamingPolicyVersions` | 200 page |

13 operations.

## Errors

| HTTP | Code |
| --- | --- |
| 400 | `invalid_request`, `invalid_channel`, `invalid_user_group_id`, `invalid_price_type`, `roaming_price_type_energy_only`, `invalid_price_per_unit`, `invalid_transport_fee`, `invalid_visit_fee`, `invalid_slabs`, `fees_not_allowed`, `slabs_not_allowed`, `effective_from_in_past`, `effective_from_too_far`, `invalid_note`, `invalid_expected_version`, `invalid_status`, `invalid_reason`, `invalid_limit`, `invalid_cursor`, `invalid_no_show_wait_minutes`, `invalid_arrival_geofence_meters`, `invalid_safety_buffer_amount`, `invalid_en_route_cancel_charges_visit_fees`, `invalid_no_show_charges_visit_fees` |
| 401 | missing/invalid bearer (auth middleware) |
| 403 | `forbidden` (permission, CPO not active, CoW off) |
| 404 | `zone_not_found`, `price_sheet_not_found`, `user_group_not_found`, `roaming_policy_not_found` |
| 409 | `price_sheet_exists`, `price_sheet_version_conflict`, `default_price_sheet_required`, `default_price_sheet_always_active`, `price_sheet_status_unchanged`, `user_group_inactive`, `roaming_policy_version_conflict`, `roaming_policy_status_unchanged`, `version_exhausted` |

Another CPO's Zone, sheet or policy answers the same 404 as a missing one.

## Not in this slice

Quote engine, bookings and holds, CoW Fixed charging start, customer price
display, Unit-to-Zone blocking on pricing, bounded promotional prices,
per-Driver policy.
