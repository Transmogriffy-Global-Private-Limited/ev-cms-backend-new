# WI-20261229 Newest charger connection and configurable office alerts

- Status: Done, live on VPS2 since 2026-12-29 (checked there with a played charger). Owner: Anubhab (built by a Claude thread). Started 2026-12-29.
- Development-plan reference: CPO network, CPO analytics.
- Outcome: (1) the HAL lets a charger's newest connection replace the older one and marks it on the connection fact; (2) the office is told when a charger keeps doing so; (3) a CPO can change or turn off five office alerts.
- Owner decisions (2026-12-29): the limits only raise alerts; there is no rate-based lockout, because that would lock out a charger on a poor network. Defaults: 3 reconnects in 10 minutes; the older alerts keep their limits. Billing, invoice, wallet and power rating alerts can't be turned off.
- Claimed surfaces: `src/cpoanalytics/` (attention, alert settings and their two routes); `src/customerauth/charging_facts.go`; `src/activity/`; migration `000117`; HAL `internal/ocpp16hal/` (WI of the same name there).
- Contract impact: optional `replaced_open_connection` on `charger.connection.updated`. `GET` and `PUT /api/v1/cpo/alert-settings` (433 operations).
- Dependencies: deploy the CMS before the HAL. An older HAL never sends the mark, so the new alert stays empty until then.
- Consumers: CPO portal, a small settings form; the alert list already shows any kind.
- Verification: PostgreSQL tests for the mark, the alert, every range at both ends, permissions, two CPOs and the routes. CMS, HAL and a simulated charger together, also with the previous HAL and with the previous CMS. A real charger was not tested.
- Non-goals: email or phone messages for alerts, blocking chargers.
