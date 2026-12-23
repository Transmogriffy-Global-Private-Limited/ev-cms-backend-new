# WI-20261223 CPO and Driver extras

- Status: Done, live on VPS2 since 2026-12-23 (with the CPO routes). Owner: Anubhab (built by a Claude thread). Started 2026-12-23.
- Development-plan reference: CPO administration, CoW fleet, CoW Drivers.
- Driver app (3 routes, 427 operations): the Driver's own stored documents with an expiry mark, view only (`src/driverduty/own_documents.go`), and a day by day work summary of hours, jobs, charges, kWh and offers (`summary.go`).
- Van fleet board and Driver board (`src/cowboard`, facts from `src/cowfleet/board.go`): one rule says what each van and Driver is doing now. ROAMING vans are judged by `cowfleet.RoamingVans` and FIXED vans by the FIXED start gate's checks; a test holds board and gate together. The number of queries does not grow with the fleet.
- One Driver's offers (`src/roaming/office_offers.go`): newest first, with totals that match the offer counts view.
- Audit gaps closed: portal settings, charger commands, staff closing or billing a charge, the CPO's support tickets and staff answers on customer tickets. Price changes keep the old price; deleted hubs, customer groups and prices keep what they were. Ticket text and configuration values are never stored in the audit log.
- Activity log (`src/activity`, permission `activity.read`, migration `000115`, one index): plain sentences from `audit_logs`. A test reads the source and fails when an audit action has no sentence.
- Owner decisions (2026-12-23): Driver documents are view only, all of them are shown, expiry only warns (30 days ahead); the log is for Owner and Admin and whoever the Owner lets; platform actions show as "TransEV platform" without a person or reason; staff sign-ins only on request; customers' and Drivers' own actions stay out; recording starts at go-live without filling in older rows; the log has no end date; the daily summary shows no money and no km.
- Non-goals: CPO route code (the CPO API branch wires the two boards, the offers list and the log); live push for the boards (they reload every 30 seconds); refusing work for an expired document.
