# CoW ROAMING van booking (customer and Driver)

A customer books a CoW van to come to their car (ROAMING). This contract
covers the van list with prices, the booking request to one or several vans,
the Driver's answer, the trip (set off, arrival, no-show wait), every cancel
with its fee, "cannot charge", the money close for bookings that end without
charging (one debit, one invoice), the booking history and the timers, and
charging under a booking: the code check at the van, Driver start, stop,
finish and "cable stowed", restarts and the close after charging, and what
the office tools (below) change for the customer and the Driver. Rules:
ADR 0018 (`decisions/0018-cow-roaming-rules.md`). Every route needs the CPO
CoW grant; the canonical shapes are in the OpenAPI (tags `App User CoW Van
Booking` and `CoW Driver Van Booking`).

## Routes

| Route | Who | Why it exists (and is not a repeat of another route) |
|---|---|---|
| `POST /api/v1/app/cow/roaming/searches` | customer | The only route that finds vans and prices them (maps distance, Zone slab, wallet check). A booking tap must name the `search_id` it answers, so the customer pays the price they saw. Sort, filters and page are part of the same call: the backend reuses its recent answer, so there is no separate page route. |
| `POST /api/v1/app/cow/roaming/bookings` | customer | The only route that opens a booking, holds the money and alerts Drivers. |
| `POST /api/v1/app/cow/roaming/bookings/{booking_id}/picks` | customer | Sends the same open booking to new vans after every offer ended; the first tap would refuse a second open booking. |
| `GET /api/v1/app/cow/roaming/bookings/current` | customer | The open booking with no id needed: the app rebuilds its screen from it on start, resume, reconnect and after each feed message. The feed only says "something changed". |
| `GET /api/v1/app/cow/roaming/bookings/{booking_id}` | customer | A known booking, also after it closed. |
| `POST /api/v1/app/cow/roaming/bookings/{booking_id}/cancel` | customer | The only way for the customer to stop a booking: free before set off, a fee after (`accept_fee` confirms it). |
| `GET /api/v1/app/cow/roaming/bookings` | customer | Booking history with bills, 20 a page. `current` shows only the open booking and `{booking_id}` needs an id the app may not have after a reinstall. |
| `GET /api/v1/app/cow/roaming/bookings/{booking_id}/invoice` | customer | The booking's invoice PDF. The charging invoice download is keyed by a charge, and a paid booking may have none (no-show, cancel on the way). |
| `GET /api/v1/app/cow/roaming/bookings/{booking_id}/debit-notes/{debit_note_id}` | customer | The GST debit note PDF for money taken after the invoice (a late final charger reading). The invoice never changes, so the extra has its own paper. |
| `GET /api/v1/app/cow/roaming/bookings/{booking_id}/credit-notes/{credit_note_id}` | customer | The GST credit note PDF for money the operator gave back for the booking. The money is already in the wallet; the invoice never changes. |
| `GET /api/v1/cpo/cow/roaming/bookings/{booking_id}/debit-notes/{debit_note_id}` | CPO staff (`cow.jobs.read`) | Staff download of the same GST debit note PDF for a van booking. |
| `GET /api/v1/cpo/cow/roaming/bookings/{booking_id}/credit-notes/{credit_note_id}` | CPO staff (`cow.jobs.read`) | Staff download of the same GST credit note PDF for a van booking. |
| `GET /api/v1/driver/roaming/current` | Driver | The Driver's open request and accepted booking: the app rebuilds from it; the Driver stream only pushes changes and is not the source of truth. |
| `GET /api/v1/driver/roaming/jobs` | Driver | The Driver's past jobs, 20 a page: `current` shows only the open request and job. |
| `POST /api/v1/driver/roaming/offers/{offer_id}/accept` | Driver | Takes the booking. |
| `POST /api/v1/driver/roaming/offers/{offer_id}/decline` | Driver | Lets the customer move on before the 2 minutes end; reason optional. |
| `POST /api/v1/driver/roaming/bookings/{booking_id}/release` | Driver | Gives a booking back any time before charging starts (free for both, no penalty). |
| `POST /api/v1/driver/roaming/bookings/{booking_id}/set-off` | Driver | Freezes the van's start point for the en-route fee (rule 11); nothing else marks "on the way". |
| `POST /api/v1/driver/roaming/bookings/{booking_id}/arrived` | Driver | Starts the no-show wait; needs the tap and a fresh position inside the geofence (rule 12). |
| `POST /api/v1/driver/roaming/bookings/{booking_id}/no-show` | Driver | Only the Driver at the place can say the customer did not come, after the CPO's wait (rule 13). |
| `POST /api/v1/driver/roaming/bookings/{booking_id}/cannot-charge` | Driver | The reason decides the door fee or nothing (rule 13). |
| `POST /api/v1/driver/roaming/bookings/{booking_id}/start` | Driver | The only way to charge under a booking: the Driver at the van starts it, and the customer's code proves the customer is there. The customer's own start route refuses while a booking is open. |
| `POST /api/v1/driver/roaming/bookings/{booking_id}/stop` | Driver | The Driver's stop with a reason; the reason decides who pays the minimum. The customer's stop route cannot carry it. |
| `POST /api/v1/driver/roaming/bookings/{booking_id}/finish` | Driver | Ends the booking between charges at once; without it the booking waits out the 10-minute restart window. |
| `POST /api/v1/driver/roaming/bookings/{booking_id}/cable-stowed` | Driver | Frees the van after the close; only the Driver knows the cable is packed. |

Customer routes need the customer `Bearer` and `X-CPO-App-ID`; Driver routes
the Driver `Bearer` and `X-CPO-App-ID`. Errors use the usual
`{"error":{"code","message"}}` body; every code is listed per route in the
OpenAPI.

## Van list

- Input: a saved car or one-off car details, and a saved address or one-off
  address details (one-off details are kept on the booking only; to keep them
  the app first calls the vehicle and address create routes). The address
  needs a map pin (`422 address_pin_required`); the car its battery capacity
  and connector types (`422 vehicle_details_required`). Or `booking_id` alone
  to pick again: that booking's car, address and Zone are used, and the vans
  already tried in it are left out.
- Zone: the nearest Zone centre among the ACTIVE Zones that contain the pin
  and sell van booking (a ROAMING price with slabs and a Roaming policy).
  Outside all of them the list is empty with `reason` `outside_service_area`.
- Each van passes the ROAMING eligibility rule (ADR 0018 rule 6; a van whose
  charger has had no connection for 5 minutes, or never had one, is left out
  and comes back by itself once the charger reconnects, or on its Driver's
  word: see "Chargers that can go offline"), is not past
  the last slab, and passes the minimum-charge check. The list shows road km,
  minutes away, spare kWh, charger power, "charge for my car %", the slab and
  the price ("total (base + GST%)", F + M + GST), what the minimum buys, and
  `top_up_needed` when the wallet cannot cover that van's minimum total. No
  van position.
- Sorts `nearest` (default), `soonest`, `most_charge`, `fastest_charger`;
  filters on road km, minimum total, spare kWh, car %, charger power (each a
  `{min, max}` range). Filters and sort apply to all vans (at most 200 per
  search) before the 10-van page is cut.
- Reuse: the backend keeps the customer's last answer in memory and reuses it
  for the same car, pin and booking for `COW_ROAMING_SEARCH_REUSE_SECONDS`
  (default 60; `reused` true). A new lookup counts against the customer
  lookup limit (`429 lookup_limit_reached`). A list can be tapped for 2
  minutes (`expires_at`); after that, or once a newer search exists, taps
  answer `409 search_expired`.
- `max_vans_per_request` is the ROAMING setting `multi_offer_max_vans`
  (default 5, 1 to 10, CPO-wide or per Zone; set with the office ROAMING
  settings, below).

## Chargers that can go offline

`chargers_can_go_offline` is an office ROAMING setting (CPO-wide or per Zone,
off by default). Off: chargers stay connected, and an offline one hides its
van. On:

- A connected charger needs nothing from the Driver.
- An offline charger (5 minutes, or never connected) keeps its van listed only
  while the Driver's last answer is "works" and at most
  `charger_check_minutes` old (default 30, 5 to 30). Otherwise the van's
  reason is `charger_check_needed`.
- "Does not work" takes the van off the list, connected or not, until the
  Driver answers "works" (`charger_not_working`).
- The Driver answers with `charger_working` on
  `POST /api/v1/driver/unit/telemetry`, always with a position and a battery
  level in the same reading (`400 charger_answer_needs_reading`). An answer
  counts only in the shift and the van assignment it was given in. That
  response and `GET /api/v1/driver/unit` carry `charger_check`: whether an
  answer is `needed`, the last one, and `valid_until`.
- The other rules stay: position within `gps_stale_seconds`, battery reading
  at most 30 minutes old.
- An answer never starts a charge: the start still needs a connected charger.
  At the door the Driver uses "cannot charge" (`CHARGER_FAULT`), which bills
  nothing.

## Booking request (first tap and pick again)

- `unit_ids` holds one van, or several (up to `max_vans_per_request`) to send
  one request to all of them at once. `Idempotency-Key` is required; a repeat
  with the same key answers the same booking (first tap: `201` when new,
  `200` for the repeat). Pick again also needs the booking `version`.
- Each picked van is priced again with one fresh maps lookup. `409
  van_just_taken` when a van is gone, `409 quote_changed` when a van's
  minimum total rose or its slab changed (a lower price is taken silently),
  `409 wallet_top_up_needed` when the booking money cannot cover every picked
  van's minimum total. Booking money is the wallet balance less the CPO
  buffer and every other open hold (the charging start rule).
- Also refused: a second open booking (`409 roaming_booking_open`; the app
  reads `.../bookings/current`), an open charge (`409
  charging_session_already_open`), an expired CPO subscription (`403
  cpo_subscription_expired`).
- Effect: one booking (status OFFERED), one offer per van (2 minutes, CPO
  setting), a wallet hold of the largest picked van hold capped at the
  booking money, a `driver.roaming_offer` message to each Driver.

## Driver answer

- Accept needs the Driver on an open duty shift, still assigned to the van,
  and the offer still open (`409 offer_expired`, `409 duty_not_active`). The
  first accept wins; every other open offer of the booking is withdrawn
  (`driver.roaming_offer_withdrawn`, not counted against that Driver). The
  booking becomes ACCEPTED, the hold shrinks to the accepted van's hold, and a
  random 6-digit code is made. The code is stored sealed (encrypted with the
  server credential key) and shown only to the customer in their booking; it
  is never in the Driver view, messages or logs.
- Decline: reason optional (1 to 500 characters). While other offers of the
  booking are still open, the hold shrinks to the largest of theirs and the
  customer keeps waiting; when none is left the booking is back at the list.
- The Driver sees only the area (locality and city), distance, car battery
  and connectors and the slab and minimum before accepting; after accepting,
  the full address and pin and the customer's first name and phone.
- Release (before setting off): free; the customer is back at the list.
- Repeating an accept, decline or release that already happened answers
  `200` with the current view.

### Past jobs

`GET /api/v1/driver/roaming/jobs` lists the bookings this Driver accepted
that are now over for this Driver, newest offer first, 20 a page
(`before` + `before_id` from `next_before` + `next_before_id`; one without
the other is `400 invalid_cursor`). A van row counts when the Driver
accepted it (`responded_at` set) and it ended (`ENDED` or `CANCELLED`); a
declined or timed-out offer is not a job, and an accepted row (also after
the close, until "cable stowed") is the current job. Each job: `job_id` (the
van row), `booking_id`, `zone` and `van` (`id`, `name` = Zone name or van
code), `given_by`, `offered_at`, `accepted_at`, `set_off_at`, `arrived_at`,
`ended_at`, `end_reason` (the van row's), `booking_close_reason` (null while
the booking is open for another van), `road_km` (quoted, only when
storable), and `charges` / `energy_wh` counted over the charges made on this
van's charger. No money, code, customer name, phone or address.

## Back at the van list, timers and cancel

- "Back at the list" (status PICKING, `last_outcome` DECLINED, EXPIRED,
  DRIVER_RELEASED or DRIVER_OFF_SHIFT): the hold is released, the code is
  removed, and `pick_by` is set 10 minutes ahead.
- Worker `roaming-booking-due` (every 5 s, required for `/health/ready`):
  ends offers after their 2 minutes (EXPIRED), closes a booking left at the
  list past `pick_by` as ABANDONED (₹0; office message
  `cow.booking_abandoned`), and gives back an accepted booking whose Driver's
  shift ended (`DRIVER_OFF_SHIFT`).
- The same worker watches the charger of a booked van until it arrives
  (ACCEPTED, EN_ROUTE). After 5 minutes without a connection the Driver gets
  `driver.booking_charger_offline` and the office `cow.booking_charger_offline`,
  once per loss of connection. The booking does not change: the Driver checks
  the charger's power and internet, and the office can give the booking to
  another van or cancel it free. Where `chargers_can_go_offline` is on, a lost
  connection warns nobody; instead the office alone gets the message when the
  booked van's Driver answers "does not work", once until the Driver answers
  "works" again. At the door, a charger that still cannot
  start is `CHARGER_FAULT` below and bills nothing.
- Customer cancel: allowed while PICKING, OFFERED, ACCEPTED, EN_ROUTE or
  ARRIVED with the current `version` (`409 booking_changed` when stale).
  Before set off it is free: open offers are withdrawn, the accepted Driver
  gets `driver.booking_cancelled`, the hold is released, the booking closes as
  CANCELLED. After set off it costs a fee (below) and the body must carry
  `accept_fee` equal to the booking's `cancel_fee`, else `409
  cancel_fee_changed` (no amount in the error: read the booking again, show
  the new fee, ask again; never retry automatically). A repeat answers `200`
  and takes nothing more.

## Trip

- Set off (ACCEPTED to EN_ROUTE): the Driver must be on shift. The van's
  place is frozen as the dispatch point: the tap's `position` (saved as a
  normal Driver-app van reading) or the latest reading not older than the
  ROAMING GPS stale time (default 5 minutes), else `409 van_location_needed`.
- Arrived (EN_ROUTE to ARRIVED): the tap's `position` or a reading at most 2
  minutes old must be inside the Zone's arrival geofence around the pin (`409
  not_at_place`). The customer gets `cow.booking_driver_arrived`; the no-show
  wait (Roaming policy `no_show_wait_minutes`) starts (`wait_ends_at`).
- When the wait ends the customer gets `cow.booking_waiting`; 30 minutes later
  with no Driver tap the office gets `cow.booking_problem`. Nothing closes by
  itself.
- No-show: only after the wait, with a fresh position inside the geofence
  (`409 wait_not_over`, `not_at_place`). Closes as NO_SHOW with the door fee.
- Cannot charge (ARRIVED): `WRONG_VEHICLE`, `WRONG_CONNECTOR`, `CAR_FULL`
  bill the door fee; `CHARGER_FAULT`, `WRONG_VAN` bill nothing and tell the
  office (`cow.booking_problem`). Closes as FAILED with `cannot_charge_reason`.
- Give-back: allowed while ACCEPTED, EN_ROUTE or ARRIVED; free, no Driver
  penalty, customer back at the van list (`cow.booking_driver_cancelled`).
- The 6-digit code shows to the customer from accept until the booking
  closes; only the first start needs it.
- Policy values (wait, geofence, both visit-fee flags), the slab list and the
  GST split are frozen into the van's quote at the tap; a booking made before
  this release falls back to the live Roaming policy and the priced sheet
  version.

## Fees and the money close (rules 10 to 13, 17 to 20)

F = the Zone's visit fees, M = the booked slab minimum, both frozen at the
tap. Every fee gets GST at the frozen Zone rate and shows as total, base and
GST.

| How it ends | Bill before GST |
|---|---|
| Customer cancel before set off, Driver give-back, idle at the list | nothing |
| Customer cancel on the way | minimum of the slab for the road driven from the dispatch point to the van's latest reading since set off (one maps route call, capped at the booked distance), never above M; + F when the en-route flag is on |
| Customer cancel at the door, no-show, cannot charge (customer side) | M; + F when the no-show flag is on |
| Cannot charge (operator side) | nothing |

- `cancel_fee` on the way is the most it can cost (M, + F with the flag);
  `cancel_fee_is_max` is true and the bill may be lower. It changes only at
  the set-off and arrival taps.
- The maps call runs before the booking transaction. If it fails, the booking
  still closes at once with `bill.status` PENDING and the hold kept; the
  worker tries again once a minute for 10 minutes, then bills the first slab
  (0 km proven, `without_maps`) and tells the office.
- Paid: one `wallet_transactions` DEBIT with `roaming_booking_id` (no
  payments row, idempotency key per booking), the balance lowered (it may go
  negative, rule 19), the hold CAPTURED at the bill. Nothing to pay: the hold
  is released, `bill.status` FREE. The live van rows end, so the van is free.
- Invoice: the invoice worker issues one invoice per paid booking
  (`cow_roaming_booking_invoices`) with a number from the same per-CPO series
  as charging invoices, renders the PDF (fee line, visit fees line when
  charged, CGST/SGST/IGST from the frozen split) and emails it like charging
  invoices. `bill.invoice.status` is PREPARING, READY or UNAVAILABLE;
  download `409 invoice_pending` until READY.
- The customer gets `cow.booking_closed` (push) when paid, else
  `cow.booking_changed`. The customer wallet list shows `roaming_booking_id`
  on the booking debit only.

## Charging under a booking (rules 14 to 17)

- Start (ARRIVED, or CHARGING between charges): the Driver on shift sends a
  connector of the van's charger (`job.charging.connectors`, `fits_car`
  compares with the car) and, for the first start, the customer's `code`.
  5 wrong codes lock it for 10 minutes (`code_locked_until`). The start is
  the normal charging start (HAL unchanged) recorded as a `COW_ZONE` start
  with the booking id; it takes no wallet hold of its own and is capped at
  the energy the booking still covers (`energy_left_wh`). The booking becomes
  CHARGING. If the van battery reading is older than 30 minutes the Driver
  gets `driver.charge_before_session` (never a blocker).
- One charge at a time: a tap while a start is on its way answers 200;
  `409 charge_starting` where the start must finish first.
- The customer stops with the app's normal stop route and
  `charging.running.session_id` (`allowed_actions` has `stop_charge`).
- Who stopped decides the bill (the first stop counts, no restart after any
  stop):

| How charging ended | Bill before GST |
|---|---|
| Customer stop, energy cap reached, Driver stop `CUSTOMER_ASKED`, finish `DONE`, unplug and no restart in 10 minutes, cancel between charges | F + the larger of M and the energy |
| Driver stop `CHARGER_FAULT`, `VAN_BATTERY_LOW`, `SAFETY`, `OTHER` (note); office close; finish `VAN_BATTERY_EMPTY`, `CHARGER_FAULT`; charger fault or silent auto-close and no restart in 10 minutes | F + the energy (M waived); nothing when no energy |
| 3 starts that never became a charge | as the line above (nothing when no energy) |

- Restart window: after an unplug (`EVDisconnected`, `Local`) or a fault the
  booking stays CHARGING with `charging.restart_until` 10 minutes ahead; a
  restart needs no code. Once the booking's energy is used up it closes at
  once.
- A first start that never became a charge returns the booking to ARRIVED
  (code needed again); the 3rd closes it as FAILED (`FAILED_STARTS`).
- Cancel: refused while a charge runs or starts (`409 charge_running`);
  between charges `cancel_fee` is the normal close and the cancel bills it.
- Finish (between charges, after at least one charge): `409 nothing_charged`
  with no charge (use cannot-charge).
- Close: one wallet debit and one invoice (visit fees line, then the energy
  at the frozen price, or the slab minimum when larger on the customer's
  side). Status COMPLETED (FAILED when nothing to pay). Above the hold the
  rule 19 meter check caps the energy and the office is told.
- After the close the Driver's job stays (`job.closed_at`) until "cable
  stowed"; the van stays busy. Without the tap the van is freed 15 minutes
  after the close (`job.charging.freed_at`); the Driver gets
  `driver.booking_closed` and the office `cow.booking_problem`.
- A charger reading that arrives after the bill is its own wallet debit with
  the booking id, worked out with the booking's price and the meter check;
  the invoice stays as issued; a lower reading is not refunded.

## Live messages

Customer feed `GET /api/v1/app/operations/realtime/stream` (only this
customer's): `cow.booking_accepted`, `cow.booking_declined` (every offer
ended), `cow.booking_driver_cancelled` (the Driver gave it back or left
shift), `cow.booking_changed` (any other change) and
`cow.booking_van_location` (the accepted van's position after each Driver
reading, until arrival: `latitude`, `longitude`, `observed_at`). All have
`resource_type` `COW_BOOKING` and `resource_id` the booking id; the first
three are followed by a `push` frame. On any `COW_BOOKING` message other than
the location, read `.../bookings/current`.

Driver stream `GET /api/v1/driver/realtime/stream`: `driver.roaming_offer`
(`booking_id`, `offer_id`, `expires_at`), `driver.roaming_offer_withdrawn`,
`driver.booking_cancelled`, `driver.booking_charger_offline` (the van's
charger lost its connection before arrival), each with a `push` frame; read
`/api/v1/driver/roaming/current` on each.

Customer, trip (3b): `cow.booking_driver_arrived`, `cow.booking_waiting`
and `cow.booking_closed`, each followed by a `push` frame.

Office (CPO staff stream): `cow.booking_offer_changed` (any booking change),
`cow.booking_abandoned` and `cow.booking_problem` (no tap 30 minutes after the
no-show wait, an operator-side "cannot charge", an en-route fee billed
without maps, a charge capped by the meter check, a van freed without "cable
stowed") and `cow.booking_charger_offline` (the charger of a van that has not
arrived yet is offline, or does not work by the Driver's own answer; `unit_id`,
`driver_id`, `charger_id`, `reason` `NO_CONNECTION` or
`DRIVER_SAYS_NOT_WORKING`, `offline_since`).

Charging (3b): customer `cow.booking_charging_changed` (start, stop, restart
window, back at the door; with a `push` frame); Driver
`driver.charge_before_session` and `driver.charge_after_session` (enter the
van charge; `push`), `driver.booking_closed` (the booking closed after
charging, or the van was freed); office `cow.booking_fault_closed` (closed on
the operator's side, not by the office itself) and `cow.van_moved_early`
(once, the van left the place before "cable stowed").

## Office tools

What the CPO portal's office routes do, and what the customer and the Driver
see:

- Board and detail (`cow.jobs.read`): every booking of the CPO with the
  customer's name and phone, Zone, status and van; the detail adds the
  wallet balance, car, place, every van asked with its frozen price, the
  hold and its changes, charges, bill and late extras. Never the customer's
  email or 6-digit code.
- Office assign (`cow.dispatch.override`): only while the booking is back
  at the van list (PICKING). The office picks one van from a list sorted by
  straight-line distance (no maps call); the van is priced with one maps
  lookup that does not count against the customer's lookup limit. The van
  gets the normal 2-minute `driver.roaming_offer`; accept, decline and
  timeout work as for a customer pick. The office may pick a van that
  already declined or missed this booking. The same customer checks apply
  (`409 wallet_top_up_needed`, an open charge, CoW access).
- Office reassign (`cow.jobs.reassign`): while ACCEPTED or EN_ROUTE and the
  van has not arrived. The old van's offer ends (`OFFICE_REASSIGNED`) and
  its Driver gets `driver.booking_assignment`; the new van gets a 2-minute
  `driver.roaming_offer` at the old van's frozen price. The booking goes
  back to OFFERED and the code is removed until the new van accepts. If the
  new van declines or misses, the booking is back at the van list as usual
  (hold released, customer told).
- Office cancel (`cow.jobs.cancel`): from PICKING to ARRIVED, only before
  the first charge starts (`409 booking_charge_started` after; the office
  stops the charge instead, which bills F + the energy with M waived).
  Nothing to pay. The booking closes CANCELLED with `close_reason`
  `OFFICE_CANCELLED`; the customer gets `cow.booking_office_cancelled`,
  a Driver with open requests `driver.roaming_offer_withdrawn`, the
  accepted Driver `driver.booking_assignment`.
- Driver request counts (`cow.jobs.read`): per Driver over a date range,
  requests, accepted, declined, missed, and withdrawn apart.
- Problems list (`cow.jobs.read`, last 7 days by default, at most 92):
  worked out when read, nothing to tick off: no tap 30 minutes after the
  no-show wait, van freed without "cable stowed", van left early, en-route
  fee without maps, 3 failed starts, operator-side "cannot charge", closed
  on the operator's side, charge capped by the meter check, late extra
  billed.
- ROAMING settings (read `cow.system.settings.read`, change
  `cow.system.settings.manage`): one CPO-wide row and one optional row per
  Zone; a Zone value wins over the CPO-wide value, which wins over the code
  default. A save replaces the whole row (a value left out goes back to the
  level below); replacing needs `expected_version`; every save keeps a
  version and an audit record.

Every office change writes an audit record with the staff member and, for
cancel and reassign, the reason.
