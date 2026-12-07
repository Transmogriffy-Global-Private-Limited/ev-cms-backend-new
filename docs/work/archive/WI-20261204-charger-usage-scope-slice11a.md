# WI-20261204 CoW slice 11a: charger usage scope

- Status: Done. On `main` as `3c770d1`, migration `000092`; CPO `?usage_scope=` filter `f209f78`. Live on VPS2 since 2026-12-04 (owner report). Archived 2026-12-07.
- Owner decision (Anubhab, 2026-12-04): CoW chargers may be specialised. Tag each charger at registration: ANY, HUB_ONLY or COW_ONLY; editable later only when it fits where the charger is. Build this before CoW Fixed charging.
- Migration `000092_charger_usage_scope` (additive column, default ANY, 3 CHECKs, guarded DOWN).
- `src/cpo`: register/edit accept `usage_scope`; hub assignment paths refuse COW_ONLY (`charger_cow_only`); views show `usage_scope` and `deployment_mode`.
- `src/cowfleet`: pairable list leaves out HUB_ONLY; pairing refuses it (`charger_hub_only`).
- Contract and screen list: `contracts/api/charger-usage-scope.md`. OpenAPI schema fields and error codes; operation count unchanged.
- Tests: `src/cowfleet/charger_usage_scope_integration_test.go` (register, edit, hub guards, pairing guards, DB backstops, DOWN guard).
