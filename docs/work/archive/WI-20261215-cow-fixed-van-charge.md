# WI-20261215 CoW FIXED van charge on the nearby list and the QR view

- Status: Done. Live on VPS2 since 2026-12-15 (`main` `510efb6`). No migration. OpenAPI 365 operations. Owner: Anubhab (built by a Claude thread). Started 2026-12-15, last update 2026-12-15.
- Development-plan reference: Active Work item 1 prerequisite (Driver notifications). Detailed plan: `plans/cow-notifications.md` slice F1.
- Outcome: the customer nearby FIXED list (`GET /api/v1/app/cow/fixed-units`) and the QR view (`GET /api/v1/app/cow/chargers/{charger_id}`) carry `charge` (usable kWh after a fixed 10% loss, percent, reading time, `stale`). The nearby list skips vans with no battery reading or one older than 30 minutes; the QR view shows a stale reading without numbers.
- Owner decisions (2026-12-10, confirmed 2026-12-15): display only; stale vans hidden from the list, starts by QR never blocked; the loss stays a fixed 10% until ROAMING makes it a CPO setting; no office-side flag.
- Claimed surfaces: `src/cowfleet/` (fixed spot, telemetry, van charge), `src/customerauth/` (FIXED list and QR view), OpenAPI (365 operations, unchanged), `contracts/api/cow-fixed-charging.md`, `contracts/api/administrative-http-api.md`, `guides/workflows/frontend-integration.md`, `plans/cow-notifications.md`, `DEVELOPMENT_PLAN.md`.
- Non-goals: battery as a start condition; a CPO loss setting; office-side "hidden from customers" view.
- Data impact: none (no migration).
- Consumers: User App (new `charge` field on both responses; vans without a fresh battery reading leave the nearby list). Drivers must keep the van charge updated (the 30-minute reminder already exists).
- Verification: PostgreSQL tests on PG16 locally: no reading = not listed and QR `charge` null; 31-minute reading = not listed; 25-minute reading = listed with usable 27 kWh for 50% of 60 kWh; newest battery reading wins over a newer position-only reading; QR stale reading shows no numbers and the start still succeeds; JSON shape over the route. Routes test and docs check at 365. Full suite: CI.
