# CoW ROAMING van booking (customer and Driver)

A customer books a CoW van to come to their car (ROAMING). This contract
covers the van list with prices, the booking request to one or several vans,
the Driver's answer, the trip (set off, arrival, no-show wait), every cancel
with its fee, "cannot charge", the money close for bookings that end without
charging (one debit, one invoice), the booking history and the timers. The
code check at the van, charging under a booking, the close after charging and
the office tools are not built yet. Rules:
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
| `GET /api/v1/driver/roaming/current` | Driver | The Driver's open request and accepted booking: the app rebuilds from it; the Driver stream only pushes changes and is not the source of truth. |
| `POST /api/v1/driver/roaming/offers/{offer_id}/accept` | Driver | Takes the booking. |
| `POST /api/v1/driver/roaming/offers/{offer_id}/decline` | Driver | Lets the customer move on before the 2 minutes end; reason optional. |
| `POST /api/v1/driver/roaming/bookings/{booking_id}/release` | Driver | Gives a booking back any time before charging starts (free for both, no penalty). |
| `POST /api/v1/driver/roaming/bookings/{booking_id}/set-off` | Driver | Freezes the van's start point for the en-route fee (rule 11); nothing else marks "on the way". |
| `POST /api/v1/driver/roaming/bookings/{booking_id}/arrived` | Driver | Starts the no-show wait; needs the tap and a fresh position inside the geofence (rule 12). |
| `POST /api/v1/driver/roaming/bookings/{booking_id}/no-show` | Driver | Only the Driver at the place can say the customer did not come, after the CPO's wait (rule 13). |
| `POST /api/v1/driver/roaming/bookings/{booking_id}/cannot-charge` | Driver | The reason decides the door fee or nothing (rule 13). |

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
- Each van passes the ROAMING eligibility rule (ADR 0018 rule 6), is not past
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
  (default 5, 1 to 10, CPO-wide or per Zone; no route changes it yet).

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

## Back at the van list, timers and cancel

- "Back at the list" (status PICKING, `last_outcome` DECLINED, EXPIRED,
  DRIVER_RELEASED or DRIVER_OFF_SHIFT): the hold is released, the code is
  removed, and `pick_by` is set 10 minutes ahead.
- Worker `roaming-booking-due` (every 5 s, required for `/health/ready`):
  ends offers after their 2 minutes (EXPIRED), closes a booking left at the
  list past `pick_by` as ABANDONED (₹0; office message
  `cow.booking_abandoned`), and gives back an accepted booking whose Driver's
  shift ended (`DRIVER_OFF_SHIFT`).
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
- The 6-digit code shows to the customer from accept until charging ends.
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
`driver.booking_cancelled`, each with a `push` frame; read
`/api/v1/driver/roaming/current` on each.

Customer, trip (3b): `cow.booking_driver_arrived`, `cow.booking_waiting`
and `cow.booking_closed`, each followed by a `push` frame.

Office (CPO staff stream): `cow.booking_offer_changed` (any booking change),
`cow.booking_abandoned` and `cow.booking_problem` (no tap 30 minutes after the
no-show wait, an operator-side "cannot charge", an en-route fee billed
without maps).
