# WI-20261224 Login limit, missed top-ups and offline vans

- Status: In progress. Owner: Anubhab (built by a Claude thread). Started 2026-12-24.
- Development-plan reference: authentication, customer wallet, CoW ROAMING.
- Outcome: (1) login limits count each visitor's own address and token renewals per session, so one busy or hostile user no longer stops everyone; (2) a paid Razorpay top-up reaches the wallet also when the app closes after payment; (3) a ROAMING van whose charger is offline is not offered, and the Driver and office are warned when it happens to a booked van.
- Owner decisions (2026-12-24): limit stays 100 per 15 minutes; Razorpay is asked for 7 days; money that is not safe to add is left for the office and named in the top-ups download; a van charger is always connected to the internet, so 5 minutes without a connection hides the van; one warning per loss of connection.
- Claimed surfaces: `src/routes/routes.go`, `src/security/client_address.go`, refresh in `src/auth`, `src/customerauth`, `src/driverauth`; `src/customerauth/razorpay.go`, `recharge_check.go`; `src/cowfleet/charger_link.go`, `roaming_eligibility.go`; `src/roaming/charger_offline.go`; `src/notify/catalogue.go`; `src/cpoanalytics/downloads_charges.go`; `main.go`.
- Data impact: migration `000116` (new columns, one index; unfinished top-ups get a check). No new route (431 operations).
- Consumers: customer app (wording while a payment is checked, `customer.top_up_arrived`), Driver app (`driver.booking_charger_offline`), CPO portal (`cow.booking_charger_offline`, van reason `charger_offline`).
- Verification: PostgreSQL tests for shared and separate addresses, forged headers, missed, refunded, mismatched, hand-credited and racing payments, outages, the end of the 7 days, offline and returning chargers and the warnings.
- Non-goals: Razorpay webhooks; charger identity; any change to FIXED vans.
