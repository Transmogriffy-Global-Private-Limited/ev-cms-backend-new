# WI-20261207 Show busy on the CoW Unit view

- Status: Done in code on `anubhab-claude` (owner merges to `main` and deploys to VPS2). Archived 2026-12-07.
- Follows `WI-20261207-cow-unit-busy.md` (ADR 0018 rule 2, `409 unit_busy`).
- Outcome: the CPO Unit view (list, detail and every Unit write response) has `busy` (true while the Unit's charger has an unfinished charging session; never for a RETIRED Unit). A busy Unit's `allowed_actions` keeps only SET_ACTIVE (MAINTENANCE Units); ACTIVE busy Units list none.
- Owner decisions (2026-12-07): add the `busy` field; keep `requireChargerIdle` (the live 409 guard) unchanged and add a separate batched query (`busyChargerIDs`, one query per page) with a test that fails when the two disagree; a busy new charger for a swap is not reflected in `allowed_actions`.
- Claimed surfaces: `src/cowfleet/unit_busy.go`, `src/cowfleet/units.go` (`unitViews`, `unitActions`), tests `src/cowfleet/unit_busy_integration_test.go`, `src/cowfleet/service_test.go`; docs: OpenAPI `CPOCowUnitView` (`busy` added, no new operations), `cow-fleet-zones.md`, `frontend-integration.md`.
- Non-goals: no migration, no HTTP handler or route change, no change to the 409 rules.
