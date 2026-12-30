# WI-20261229 Customer stop without a reason

- Status: Done, archived 2026-12-30. Owner: Anubhab (built by a Claude thread). Started 2026-12-29.
- Development-plan reference: customer charging.
- Problem: the stop reason is optional for the app, but the HAL refuses a stop without one (`422`). The app got `202` while no stop reached the charger; within about a minute the session went back to `ACTIVE`. A reason over 100 characters (the contract allows 200) stopped the charge, but the completion did not fit `charging_sessions.requested_stop_reason`, so the bill was never settled.
- Outcome: CMS sends `stopped_by_customer` when the reason is missing or blank, and the first 100 characters of a longer one.
- Claimed surfaces: `StopCharging` in `src/customerauth/charging.go`.
- Contract impact: no new route or code, no migration (433 operations). OpenAPI and the HTTP contract describe the default and the 100 characters.
- Consumers: User App, no change needed.
- Verification: CMS, HAL and a played charger together, before and after the fix (a real charger was not tested). PostgreSQL tests for a missing, blank, normal and long reason up to the settled bill, and for the customer's stop of a van booking charge. The fake HALs in both test packages now refuse a blank reason like the real one.
- Non-goals: changing the HAL's rule; the Driver's, staff and automatic stops, which always carry a reason.
