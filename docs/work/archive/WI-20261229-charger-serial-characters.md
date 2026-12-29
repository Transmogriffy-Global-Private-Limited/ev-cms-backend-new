# WI-20261229 Charger serial numbers the charger layer can take

- Status: Done, live on VPS2 2026-12-29 (`001dbfa`). Owner: Anubhab (built by a Claude thread). Started 2026-12-29.
- Development-plan reference: CPO network.
- Problem: the CMS accepted any serial number up to 100 characters. The HAL refuses a charger whose serial has a space, `/` or a non-English character (`422`), so that charger was saved but could never connect.
- Outcome: creating or editing a charger with such a serial returns `400 invalid_serial_number` with a message that says what is allowed. An edited serial is sent to the HAL at once; before, it waited for the next status change or charge start.
- Claimed surfaces: `src/cpo/service.go` (charger create and update).
- Contract impact: no new route or code, no migration (433 operations). OpenAPI has the allowed characters.
- Existing data: chargers that already have such a serial are not changed. Staff correct the serial, and the mapping reconciler then sends the charger to the HAL.
- Consumers: CPO portal, no change needed: it already shows the backend's message.
- Verification: unit tests for both calls; PostgreSQL test for the edit, an unchanged serial, a refused serial and a failing HAL; CMS and HAL together.
- Non-goals: changing the HAL's rule.
