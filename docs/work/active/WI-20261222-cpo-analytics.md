# WI-20261222 CPO analytics engine

- Status: In progress. Slices 1-2 built. Owner: Anubhab (built by a Claude thread). Started 2026-12-22.
- Development-plan reference: CPO administration (analytics).
- Outcome so far: slice 1, failed starts close (`src/halops/operations.go`, `src/customerauth/charging.go`): 2 minutes after a start's window ends, and only when HAL then confirms no charge, the hold is released, the connector and customer are free, the reason is kept (`CLOSED_NO_CHARGE` command) and the customer gets `customer.charge_not_started` with the next step. A start never sent to HAL closes the same way. A late start still becomes a billed session.
- Slice 2, the base: migration `000111` (date indexes, starting status rows); `commercial.SplitGST`, now also used by invoices; `src/cpoanalytics` with Indian-time ranges and the one definition of money (completed wallet debits for charges and bookings, on the day taken) and of a counted charge (on the day its bill was taken).
- Owner decisions (2026-12-22): failed starts are fixed first; close after the 6-minute window plus a 2-minute margin; every problem the views show also says what happens next; charges are told apart as hub, CoW Fixed and CoW Roaming, with a shared tag and filter for the CPO lists.
- Non-goals: CPO route code (CPO API branch); CSV downloads and the GST report.
- Data impact: starts already stuck are closed by the first recovery passes after deploy.
- Verification: `TestFailedStartIsClosedWithPostgreSQL`, `TestStartNeverSentIsClosedWithPostgreSQL`, `TestLateStartAfterCloseIsChargedWithPostgreSQL`. Not yet checked with a real charger. Money: `TestMoneyIsTheWalletDebitsWithPostgreSQL` (two CPOs, Indian midnight), `TestAnalyticsReadsBookingMoneyPostgres` (real booking bills); `TestAnalyticsBaseStartingRowsWithPostgreSQL`.
