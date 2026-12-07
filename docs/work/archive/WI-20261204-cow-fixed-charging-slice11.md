# WI-20261204 CoW slice 11: CoW Fixed charging

- Status: Done. On `main` as `d93b935`, migration `000093`, 368 OpenAPI operations. Live on VPS2 since 2026-12-04 (owner report). Archived 2026-12-07.
- Owner decisions (Anubhab, 2026-12-04): same limit/billing matrix as hub charging; a start requires an assigned ACTIVE Driver on an open duty shift and the Unit's GPS fresh (under 30 minutes) and inside its Zone. Built on top of the charger usage scope (slice 11a).
- Migration `000093_cow_fixed_charging` (nullable intent/session tariff for COW_ZONE only, site kind, CoW refs, service location snapshot, MOBILE chargers may be ACTIVE, guarded DOWN).
- `src/cowfleet/fixed_charging.go`: Unit readiness (`FixedChargingSiteForCharger`).
- `src/customerauth`: COW_ZONE charging site beside the hub site (hub first, unchanged); Zone price and GST snapshots; chargeability; customer `GET /api/v1/app/cow/chargers/{charger_id}`.
- `src/cpo`: MOBILE chargers may be switched ACTIVE without a hub; `src/cowfleet` drops a charger leaving its Unit to INACTIVE. `src/invoice`: CoW Unit/Zone service location.
- Tests: `src/customerauth/cow_fixed_charging_integration_test.go` (gate, every readiness reason, start evidence, hub unchanged, maintenance/duty end, matrix equivalence with hub, MOBILE ACTIVE rules, DOWN guard), `src/invoice/cow_location_test.go`.
- Later (11b): Driver "set FIXED spot", customer nearby FIXED Units list, CPO "Units on FIXED duty" view.
