# WI-20261204 CoW slice 8: Zone pricing and Roaming policy

- Status: Done. On `main` as `8bb28de`, migration `000091`; CPO routes `9b4297b`. Live on VPS2 since 2026-12-04 (owner report). Archived 2026-12-07.
- Owner decisions (2026-12-04): a Zone can run FIXED and ROAMING; one applicable Zone price per mode is required for that mode to be enabled; GST comes from the Zone; build machinery only so the CPO API team's pending fleet/duty route merge does not collide (no OpenAPI or route test edits).
- Migration `000091_cow_zone_pricing` (additive, guarded DOWN): price sheets, immutable price versions with `effective_from`, distance slabs, Roaming policies and their versions. `tariffs` untouched.
- `src/cowpricing`: staff machinery (13 methods), `ResolveZonePrice`, `ResolveRoamingPolicy`, `ZoneReadinessAt`, route helpers.
- CPO staff routes (13) for the CPO API team: `contracts/api/cow-zone-pricing.md`.
- Tests: validation, slab lookup, scheduled versions and ties, group override on/off, readiness, policy override, permissions, tenancy, CoW off, DB CHECKs, DOWN guard (PostgreSQL 19 and 17).
- Not in this slice: quote, booking, CoW Fixed start, customer price display.
