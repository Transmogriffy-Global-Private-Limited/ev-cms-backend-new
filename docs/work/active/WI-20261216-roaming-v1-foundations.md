# WI-20261216 CoW ROAMING v1 foundations: maps plug, ROAMING tables, shared checks

- Status: In progress. Owner: Anubhab (built by a Claude thread). Started 2026-12-16, last update 2026-12-16.
- Development-plan reference: Active Work item 1 (CoW ROAMING, ADR 0018).
- Outcome so far: the maps plug (`src/maps`) with the `dummy` provider, the backend-only provider setting (migration `000102`), `cmd/maps-provider` to show or change it (test call first), in-memory answer reuse and per-customer lookup cap (rule 28), monthly usage counters per provider and the 80% `maps.usage_alert` platform event, `MAPS_REQUEST_TIMEOUT` and `MAPS_<PROVIDER>_API_KEY` key slots, the shared HTTP client with error mapping and the `src/maps/mapstest` fake-server kit for adapter tests.
- Decisions (owner, 2026-12-16): build on the dummy provider; the real company's adapter comes after the seniors' pick; no automatic fallback; answers reused only in memory, never stored; the alert is a SuperAdmin platform event; the provider reader re-reads every 30 s and is not a supervised worker.
- Claimed surfaces: `db/migrations/000102_*`, `src/maps/`, `cmd/maps-provider/`, `src/config/config.go` (maps settings), `main.go` (maps wiring), `docs/SCHEMA.md`, `contracts/configuration.md`, `contracts/realtime/platform-events.md`, `guides/operations/dev-hosting.md`, ADR 0018 "Not decided", `DEVELOPMENT_PLAN.md`, `.env.example`.
- Non-goals: any HTTP route or served field; a real maps company's adapter; phone push.
- Data impact: three new tables; the setting row starts as `dummy`. No existing table changes.
- Consumers: none yet (no route uses the plug). Backend engineers use `cmd/maps-provider` on VPS2.
- Verification: PostgreSQL tests for reuse rules (5 minutes, van moved over 200 m, pin moved, tap reuse under 60 s, per CPO and per provider), the 10 lookups per 10 minutes cap, usage counters, the alert once per month at 80% with quoting continuing, an unknown provider stopping quotes without stopping the server, provider change with test call and change row; unit tests for the dummy numbers and HTTP error mapping without leaking URL or key. OpenAPI unchanged at 365 operations.
