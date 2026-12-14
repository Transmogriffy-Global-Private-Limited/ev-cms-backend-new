# WI-20261214 CoW Driver notifications (notification core, Driver live stream, reminders)

- Status: In progress on `anubhab-claude`. Owner: Anubhab (built by a Claude thread). Started 2026-12-14, last update 2026-12-14.
- Development-plan reference: Active Work item 1 (Driver notifications). Detailed plan: `plans/cow-notifications.md`.
- Outcome: Driver and office actions publish catalogue messages through `notify.Publish` in the same transaction; the Driver app gets its own live stream with a push copy of each push message; the duty-limit worker warns before a shift's time limit and reminds Drivers (and the office) when the van's charge or location is 30 minutes old.
- Owner decisions (2026-12-14): push copies are a second SSE frame of the same event (nothing extra stored); a Driver stream opened with no cursor starts from now; reminders count from the later of the last reading and the shift start, only while a Unit is assigned; staff-typed reasons and notes stay out of messages; Unit messages go to the Unit's current Driver; the office stream sees every CoW record.
- Claimed surfaces: `db/migrations/000100_cow_driver_notice_marks.*`, `src/notify/`, `src/driverduty/` (staff, driver, worker, router), `src/cowfleet/` (assignments, units, fixed spot, driver mode), `src/operationalrealtime/service.go`, `main.go`, `contracts/realtime/operational-events.md`, `SCHEMA.md`, `plans/cow-notifications.md`.
- Non-goals: phone push (device tokens, push outbox, provider sender); customer CoW messages (with the van booking slices).
- Slices: 1 notification core + migration + existing actions publish (no route); 2 Driver live stream; 3 shift-end warning and stale reminders.
- Verification so far: slice 1 PostgreSQL tests (message order, payloads, no staff text, customer feed sees none, office feed sees all), every existing `driverduty` and `cowfleet` test runs with publishing on; migration down/up round trip run locally.
