# WI-20261224 Private charger ID and one device per Driver

- Status: Done, live on VPS2 since 2026-12-24 (owner report). Owner: Anubhab (built by a Claude thread). Started 2026-12-24.
- Development-plan reference: CPO network, CoW Driver authentication.
- Outcome: (1) a new charger connects with its own private ID instead of the public ID printed on its QR code; (2) a Driver is logged in on one device at a time, and a new device can log the older ones out.
- Owner decisions (2026-12-24): existing chargers keep their ID; no "change private ID" action yet; staff who can open a charger see its private ID; an app that does not send the new field logs the older device out without asking; a Driver may change phones during a job; the office is not told.
- Claimed surfaces: `src/cpo/service.go` (charger creation, ID generator); `src/driverauth/` (login verify, access check, refresh); `src/activity/catalog.go`; the charger and Driver sign-in docs.
- Data impact: no migration, no new route (431 operations).
- Consumers: Driver app (`log_out_other_devices`, `409 other_device_active`, `401 logged_in_elsewhere`), after the backend is live because older versions refuse the new field. CPO portal: no change needed.
- Verification: PostgreSQL tests for both IDs, used IDs, the address, the charger-layer record and the customer view; for asking, continuing, wrong codes, old apps, simultaneous logins, other accounts, an open live stream and a phone change during a job.
- Non-goals: blocking repeated wrong IDs, one connection per charger, customer and staff logins.
