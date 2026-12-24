# ADR 0018: CoW ROAMING Booking, Dispatch, Charging and Settlement Rules

Status: Accepted by the owner on 2026-12-07. Booking, matching and quote
rules revised by the owner on 2026-12-09 (rules 3, 5 to 11, 13, 14, 17 and
25 to 31). Rules 5 (slots note), 9 and 20 revised by the company admins on
2026-12-14. Rule 8 revised by the owner on 2026-12-16 (one request may go to
several vans at once). The ROAMING booking flow is being built: the maps plug
(`000102`), the booking tables and ROAMING settings (`000103`, `000104`), the
Unit-busy and eligibility checks (rules 2 and 6) and the booking money paths
(rules 18 and 24) exist, and so do the van list with prices, the booking
request to one or several vans, the Driver's accept, decline and give-back,
the 2-minute offer timeout and the 10-minute idle close, setting off,
arrival and the no-show wait, every cancel with its fee, no-show, "cannot
charge" and the money close for bookings that end without charging (rules 10
to 13 and 17 to 20 for those endings: one debit, one invoice; `000105`;
`contracts/api/cow-roaming-booking.md`). The code check at the van, charging
under a booking, restarts and the close after charging are built too (rules
14 to 17; `000106`). The office tools (board, assign, reassign, cancel,
problems list, ROAMING settings) are built as backend services; their CPO
routes come separately. Values marked "CPO setting" are typed in by the CPO. Never invent slab,
fee or tax values.

## Terms

- **F**: the Zone's ROAMING transport fee plus visit fee.
- **M**: the minimum charge from the Zone's distance slab for the shortest
  ROAD route km (from the maps provider) from the Unit to the service address.
  Each van has its own M. The customer pays at least M once charging happens.
- **Spare**: the van battery kWh a customer's car can actually receive: the
  Unit's latest battery reading times (1 minus the loss factor). The loss
  factor is a CPO setting, default 10%, range 0 to 30%. It is the only loss
  applied (no separate idle or driving loss).
- **B**: the safety buffer from the Roaming policy.
- **Booking**: one customer request, paid once when it resolves, that may span
  several charging sessions.

## Already decided before this ADR (still in force)

- One debit per booking: the wallet is held at booking and debited once when
  the booking resolves. GST comes from the Zone, never the customer address.
  Booking distances (M, en-route cancel) are road routes from a maps
  provider (revised 2026-12-09). The Zone circle, the FIXED nearby list and
  the arrival geofence stay straight-line. F stays flat: road km only picks
  the M slab.
- A customer no-show after the driver reached forfeits M. If the customer
  cancels while the driver is en route, they pay the slab minimum for the
  distance travelled. A driver cancel carries no penalty for the driver.
- ROAMING is priced per kWh only. Every slab and fee is typed by the CPO, and
  a ₹0 first slab is allowed. Whether F is charged on an en-route cancel or a
  no-show is a per-Zone policy flag (`cow-zone-pricing.md`).

## Fleet and mode

1. A Unit is in one Zone at a time. Only CPO staff assign the Zone.
2. A Unit's Zone or mode changes, its Zone unassignment, charger swap,
   MAINTENANCE and retire are refused with `409 unit_busy` while its charger
   has an unfinished session or an open booking. An idle on-duty Driver does
   not block. Built in the service layer (`src/cowfleet/unit_busy.go`): a
   Unit is in a booking while it has a van row that is offered or accepted;
   the code stays `unit_busy` and only the message says it is a booking.
3. A Driver may switch their own assigned Unit's mode (never its Zone) only
   while on duty and only when the per-Driver toggle set by CPO staff is on.
   The toggle is ON by default (owner, 2026-12-08). The rule 2 check and the
   Zone-ready check apply. Turning the toggle off blocks only future switches.
   The Unit and its history name the Driver as the actor (`updated_by_driver_id`,
   `changed_by_driver_id`, change `MODE_CHANGED`). See
   `contracts/api/cow-unit-driver-assignment.md`.
4. Mode minutes are the on-duty minutes while the Unit is in that mode, taken
   from duty shifts plus `cow_unit_history`. They are advisory only.

Note (slice 11b, owner 2026-12-08, not a numbered rule): the Driver marks
where a FIXED Unit stands (point inside the Zone, label); CPO staff may set or
clear it as backup and an office spot wins. It is display only and never
changes the FIXED start gate. It ends with the duty shift, a Zone or mode
change, Zone or Driver unassign, MAINTENANCE or retire. The Driver app posts
GPS at least every 30 minutes on duty. Built and live since 2026-12-08 (CPO
routes since 2026-12-09). See `contracts/api/cow-fixed-charging.md`.

## Quote, booking and dispatch

5. Bookings are for now only (no scheduling). The customer types no ₹ limit,
   no wanted % and no battery-now %. The customer picks a car (a saved car,
   or one added at booking; battery capacity and connector are required for
   ROAMING) and an address (a saved one, or one added at booking, by pin or
   typed text). "Save to my cars" and "save to my addresses" are ticked by
   default; unticked, the car or address is kept on that booking only. If the
   maps provider is down or finds no route, no van list and no quote are
   shown; a distance is never guessed. ROAMING offers no TIME limit, so every
   ROAMING cap is a Wh cap.
   Note (company admins, 2026-12-14): scheduled arrival-window slots come
   after ROAMING v1 is live (`plans/roaming-slots.md`). v1 keeps the slot
   seams S1 to S9 from that plan.
6. Matching: the customer picks one van from a list (owner, 2026-12-09; this
   replaces the automatic broadcast). The list shows every eligible Unit in
   the booking's Zone. A Unit is eligible when:
   - it is in ROAMING mode and its Driver is on duty,
   - its GPS is fresh (rule 29),
   - its battery reading is at most 30 minutes old (owner, 2026-12-10; the
     Driver is warned at 25 minutes, `plans/cow-notifications.md`),
   - its charger has not been without a connection for 5 minutes or more
     (owner, 2026-12-24; one that never connected counts as offline). A CPO
     whose chargers can go offline says so in a setting, for all its Zones or
     for one (default off). There an offline charger is fine while the Driver
     has confirmed that it works, with position and battery, within the time
     the CPO set (default 30 minutes), and a Driver's "does not work" hides
     the van until the Driver says it works (owner, 2026-12-24),
   - its connector matches the customer's car,
   - it is not in a charging session, not in a booking and not holding an
     offer,
   - its Spare is at least the G1 floor (CPO setting, default 10 kWh), and
   - MC1 (CPO toggle, default ON): its Spare is at least the kWh that its own
     M buys at the customer's price, plus a CPO margin (default 0%).
   A van whose road km is past the Zone's last slab is hidden (it has no
   price). Below G1 the Driver and the office get a low-battery alert.
   One function makes the checks above except MC1 and the last-slab check,
   which need the road km and are made by the quote (`RoamingVans` in
   `src/cowfleet/roaming_eligibility.go`; "on duty" is the same shared
   check every Driver path uses, `src/cowfleet/on_shift.go`).
7. If no Unit is eligible, the customer sees "no van available now" and no
   booking is made.
8. Tapping a van locks it (it vanishes for other customers; a second tap
   shows "just taken"), places the wallet hold (rule 14) and sends that Driver
   an offer for 2 minutes (CPO setting). The customer may instead send one
   request to several vans of the list at once (owner, 2026-12-16; at most 5,
   CPO setting 1 to 10): each is offered at the same moment, every picked van
   must pass the minimum-total wallet check, the hold is the largest of their
   holds and shrinks to the winner's on accept, and each van keeps its own
   frozen quote (the customer pays the winner's). The first Driver to accept
   gets the booking; the other offers are withdrawn and count as neither a
   decline nor a miss for their Drivers. When the last open offer is declined
   or times out, the hold is released, the customer returns to the list with
   their filters kept, and the vans tried are hidden for this booking. The
   customer may pick again any number of times, free. A booking left at the
   list for 10 minutes closes as abandoned (₹0, the office is told).
9. CPO staff keep a manual assign and reassign override as an office
   fallback. A Driver who declines or ignores an offer gets no penalty.
   Declining takes one tap; a reason is optional (company admins,
   2026-12-14). The office sees per-Driver counts of declined and missed
   offers. A Driver cancel before confirming returns the customer to the
   list, free. Nearest-first is deliberate (van fuel economics): there is no
   fairness rule, and offers are logged per Driver.

## Arrival, cancel and no-show

10. A customer cancel before a Driver accepted or set off is free, and the
    whole hold is released.
11. En-route cancel: the distance is the road route from the Unit's position
    frozen at dispatch to the Driver's last reading since dispatch, however
    old, capped at the booked km. The customer pays that distance's slab
    minimum (plus F if the Zone flag says so), capped at the booked M. With no
    reading since dispatch the proven distance is 0 km, which bills the first
    slab. The booked distance is frozen at booking; if the chosen maps
    provider's terms forbid storing km, the booked slab and ₹ are frozen
    instead (decided with the provider pick).
12. "Driver reached": the Driver taps Arrived, and it counts only if a GPS
    reading at most 2 minutes old is inside the arrival geofence. After the
    no-show wait, a no-show also needs a fresh reading still inside the
    geofence.
13. No-show, a customer cancel after the van arrived but before charging,
    and cannot charge for a customer-side reason (wrong vehicle or
    connector declared, car already full on arrival): the customer pays M,
    plus F if the Zone's no-show flag is on. Cannot charge for a CPO-side
    reason (charger fault, incompatible Unit sent): ₹0.

## Charging and restart

14. The hold, placed when the customer taps a van, is F + the larger of M
    and (the customer's per-kWh price times the smaller of the van's Spare
    and the car's battery capacity), plus GST, plus B, capped by the wallet
    balance. This mirrors the rule 17 bill, so M is always covered. If the
    balance is below F + M + GST for that van, the van cannot be picked ("Top
    up to book this van"). B covers a small overshoot before the stop lands;
    a CPO may set it to 0 (rule 19 still applies past the hold). Each start is
    capped at the energy the hold covers without B (never above the van's
    Spare) minus the Wh already delivered in the booking, through the normal
    HAL start (`energy_limit_wh`, no HAL contract change).
15. A faulted session may restart under the same booking: no second F or M,
    and no new OTP. Edge rules:
    - a restart is refused while a previous session is open or stuck;
    - a customer-initiated stop (per HAL stop reason) ends the booking with no
      restart;
    - after an accidental unplug (`EVDisconnected`) a restart without OTP is
      allowed for 10 minutes, then the OTP is needed again;
    - no restart once the budget is used up or overshot;
    - 3 failed starts with nothing delivered close the booking as a charger
      fault at ₹0, or at F + metered (M waived) if some energy was delivered;
    - if the van battery runs out, there is no restart and the customer pays
      F + metered (M waived);
    - a different van is not supported in v1: the booking closes as a fault
      and the customer rebooks;
    - a late completion of an earlier session is recomputed at booking close,
      and any excess goes through the overshoot rule;
    - a booking row lock allows one active session.
16. The van may move only after HAL reports the session ended and the Driver
    taps "cable stowed". Moving earlier is flagged, not blocked.

Built for rules 14 to 16 (owner decisions, 2026-12-17): the Driver starts
each charge in the Driver app with a van connector; the customer's 6-digit
code is needed for the first start only, and 5 wrong codes lock it for 10
minutes. The charge under a booking takes no wallet hold of its own and no
subscription check (the booking already passed them). Who stopped decides
the bill: the customer's stop (or the energy cap) bills like a normal close;
the Driver's stop carries a reason (`CUSTOMER_ASKED` bills like the
customer's stop; `CHARGER_FAULT`, `VAN_BATTERY_LOW`, `SAFETY`, `OTHER` with a
note bill F + metered, M waived) and is sent to HAL as the operator's stop
with the reason, HAL unchanged; an office close bills F + metered, M waived;
the first stop counts; no restart after any stop. An unplug or a charger
fault opens a 10-minute restart window (no code); when it ends the booking
bills (an unplug like a normal close, a fault with M waived). A silent
auto-close counts as a fault. The Driver may end the booking between charges
(`DONE` like a normal close; `VAN_BATTERY_EMPTY`, `CHARGER_FAULT` with M
waived). The customer cannot cancel while a charge runs; between charges a
cancel bills like a normal close. A failed first start returns the booking to
"at the door" (code needed again); the 3rd failed start closes it. The van
stays busy after the close until "cable stowed"; without the tap it is freed
15 minutes after the close and the office is told. A van seen outside the
arrival geofence after arriving and before "cable stowed" is flagged to the
office once.

## Money

17. A normal close bills F + the larger of M and the metered energy, plus GST,
    debited once. Holds are released the moment a booking resolves. A booking
    issues one invoice (F, energy or M, GST); sessions owned by a booking issue
    none of their own. Built: bill reasons `CHARGED` and `CHARGED_FAULT`; above
    the hold, the rule 19 meter check caps the energy and the office is told.
    A charger reading that arrives after the booking was billed is its own
    wallet debit linked to the booking (owner, 2026-12-17), worked out with
    the booking's own price and the rule 19 meter check; the invoice stays as
    issued, the extra gets a GST debit note (rule 22) and a lower reading is
    not refunded.
18. Session settlement in CMS (`settleCompletedSession`) skips its own
    per-session debit for sessions owned by a booking (`roaming_booking_id`
    set, copied from the start), and the booking debits once. This is CMS
    billing code; HAL and the HAL fact contract are unchanged. Built: a
    booking-owned charge ends COMPLETED with `settlement_status` `BOOKING`,
    no debit, payment or invoice of its own, no overshoot or meter check of
    its own, and its own start hold (zero) captured; a late reading after a
    close is recorded and not debited (`late_status`
    `RECONCILIATION_REQUIRED`) until the booking close handles it; the CPO
    "settle at no more than the hold" action leaves it alone; the invoice
    worker skips it. The money a start may use counts a HELD booking hold
    like a start hold.
19. **Overshoot, for all charging (Hub, FIXED and ROAMING):** the actual metered
    amount is debited even past the hold, and the wallet may go negative. This
    replaces the old RECONCILIATION_REQUIRED outcome for over-hold settlement.
    A negative wallet blocks new starts until topped up. Built as one full
    debit per session (no separate overshoot row), recorded in the charging
    trace (hold and overshoot amounts); invoices are unchanged. Meter sanity
    guard: above the hold, energy over the charger's `max_power_kw` (the
    connector's rating when that is 0) x session hours x 1.10 is impossible.
    Such a charge is billed at once (owner, 2026-12-22) on its last believable
    reading, or else on the most the charger could give, never above the hold;
    the reported reading and the reason are kept and the office is told. If
    the reading was true and the rating wrong, the company bears the
    difference. With no rating at all nothing is checked and the office is
    asked to fill it in. For a booking the energy is capped at the most the
    charger could give (rule 17).
20. GST at the Zone's charging rate is added to every fee charged when no
    energy was supplied: the en-route cancel (rule 11), and the no-show, the
    cancel after arrival and the customer-side cannot-charge (rule 13)
    (company admins, 2026-12-14).

## Stuck sessions (all chargers)

21. A session with no HAL fact for the stuck timeout is auto-closed: billed on
    the last accepted meter value, with an audit reason. The timeout is a CPO
    setting with a default of 30 minutes, allowed range 10 to 240. The customer
    or CPO staff can also close one by hand. Widened (owner, 2026-12-22): a
    charger that stays `UNKNOWN` for the timeout after a HAL restart counts as
    away; a silent session whose online charger shows no charge on its
    connector is closed too (its end message was refused or lost); a staff
    close HAL did not answer is remembered and finishes by itself, unless the
    charger is still charging when it is back.
22. When the charger comes back, the stop is retried. If no power flowed after
    the close, nothing more happens. Otherwise the late completion is deduped
    and the extra energy is billed per rule 19.
    Built and live (owner decisions in
    `docs/work/archive/WI-20261208-stuck-session-close.md`): auto-close only
    in the cases of rule 21 and when HAL answered a stop request;
    the CPO timeout applies live to running sessions; the session ends at the
    last accepted meter reading's time; CMS polls HAL for 7 days for the
    charger's end; the late extra is its own wallet debit with its own GST
    debit note (owner, 2026-12-22: own `DN` number series, emailed, the
    customer is told; the issued invoice is unchanged), an impossible late
    extra is not taken and is shown to the office, a lower late meter is not
    refunded. Customer close after 10
    minutes of silence; CPO staff close with permission
    `charging_sessions.close` and a reason (`POST /api/v1/cpo/charging-sessions/{id}/close`). Contract:
    `docs/contracts/api/administrative-http-api.md` section 12.4.3.
23. **HAL exception (owner-approved, 2026-12-07):** HAL keeps one stop workflow
    per transaction. A failed send stays `AMBIGUOUS` and is never re-sent, and
    an `AMBIGUOUS` stop also disables HAL's automatic Wh cap stop on reconnect.
    One HAL change is allowed: re-arm an `AMBIGUOUS` stop when that charger
    reconnects. Built and live on HAL `main` after the cross-verification plan
    was agreed: once the charger has been connected for 30 s, HAL
    returns its `AMBIGUOUS` stops to `PERSISTED` (transaction still open,
    ambiguity from before this connection, under 5 attempts, no later
    transaction on the connector) and re-sends RemoteStop with the same
    transaction ID; linked STOP commands get `command.updated` `PERSISTED`.
    A re-armed stop is `PERSISTED`, so the Wh cap stop works again. CMS needs
    no code change and keeps the session `STOP_PENDING` until
    `transaction.completed`; the interim "CMS must not stop while offline"
    rule was never built and is dropped. After a charger rejects a stop
    (follow-up 1.3b, owner 2026-12-09, all chargers), HAL re-arms it for a
    new stop reason: a CMS stop at once, a Wh cap or duration deadline after
    60 s and under 5 attempts. CMS returns the session to `ACTIVE` on the
    rejection, and a stop tap or close after a rejection sends a new stop.
    Built and live on VPS2 (HAL and CMS) since 2026-12-10.
    A charger that accepts the stop but keeps charging (owner 2026-12-15, all
    chargers): HAL re-sends the stop while the meter keeps rising (20 Wh or
    more since the latest acceptance, 90 s after the first acceptance, 60 s
    between re-sends, at most 3 times) and then reports `stop_ignored`. CMS
    records the first acceptance and its meter; on `stop_ignored`, or on a
    rejection after an acceptance (the charger no longer knows the charge),
    the session stays `STOP_PENDING`, is flagged for the office
    (`stop_ignored`) and is billed only up to the accepted meter and time;
    energy after that is the CPO's loss. A charger that accepted the stop,
    whose meter has not risen and whose connector no longer shows a charge,
    may be closed although it is online: by the customer after 10 minutes, and
    automatically after the CPO's stuck-session timeout (close reason
    `stop_accepted_charger_finished`), billed on the last reading.
    Built and live on VPS2 (HAL and CMS) since 2026-12-15.
24. **One open session per customer account (owner, 2026-12-07), all
    chargers:** a customer with an open start or session (including one
    awaiting reconciliation) cannot start another on any connector
    (`409 charging_session_already_open`; chargeability shows
    `CUSTOMER_SESSION_OPEN`). A same-connector retry still returns the
    existing start. Stuck rows are cleared by rule 21. Extended for ROAMING
    (owner, 2026-12-15): while the customer has an open booking (first van
    tap until the booking closes) no Hub or FIXED start is admitted
    (`409 roaming_booking_open`, checked before the charger's live state and
    again under the wallet lock; chargeability shows `CUSTOMER_BOOKING_OPEN`);
    a booking is not placed while a session is open; one open booking per
    customer. Only a start under that booking (the Driver's start with the
    customer's code) is admitted while it is open. Built (refusal and
    chargeability).

## ROAMING van list, card and operations (owner, 2026-12-09)

25. The van list is paginated, 10 per page. The backend reuses its last
    answer for the same customer, car and pin for a short window (server
    setting `COW_ROAMING_SEARCH_REUSE_SECONDS`, default 60 s) and the filters,
    sort and page are applied to all of it; a list can be tapped for 2
    minutes. The default sort is nearest road km. Other sorts: soonest arrival,
    most charge, fastest charger.
26. Filters, list-only (not stored, no effect on the quote), each a free-typed
    range where an empty side is open-ended ("min 30, max empty" is 30 and
    up): road km (with slab chips as a shortcut), minimum total ₹ (F + M + GST
    of that van), Spare kWh, "charge for my car %" (Spare divided by the saved
    car's capacity; "can fill" at 100% or more), and charger power (the paired
    charger's rated `max_power_kw`). No other filters.
27. Each van card shows: van code, road km, minutes away, Spare kWh, "up to X
    kW", the slab label ("Slab N, min ₹X") and the quote (F + M + GST +
    per-kWh) at the customer's resolved price, tagged when a customer-group
    override applies. It also warns: "Minimum charge buys about N kWh (about P%
    of your battery). If your car takes less, you still pay it." After the
    Driver accepts, the customer sees the Driver's name and a call button
    with the real number (for now), hidden once the booking ends.
28. Maps economy: a straight-line prefilter (road km is never shorter), then
    one matrix call for the rest (ETA from the same call, not traffic-aware in
    v1); a per-van result is reused for 5 minutes unless the van moved more
    than 200 m or the pin moved; a refresh reuses the cache; a tap re-checks
    with one fresh lookup. Caps (CPO settings): reuse a same van and pin result
    under 60 seconds; at most 10 fresh lookups per customer per 10 minutes; an
    ops alert at 80% of the monthly free quota, quoting continues.
29. The Driver app posts GPS every 60 seconds while on duty in ROAMING (Android
    foreground service, iOS background location); after 5 minutes without a
    reading the van is hidden from the list and the Driver gets a "location
    off" warning. Onboarding asks the Driver to turn off battery optimisation.
    Both numbers are CPO settings.
30. Van recharging has no system rule in v1. The Driver app shows an advisory
    "start your shift above X%" (CPO setting, default 80%); G1 is the only
    enforced floor. No separate van reserve is kept.
31. Driver offers need push notifications (FCM/APNs) and an SSE stream while
    the Driver app is open. The backend has neither today; this is a ROAMING
    prerequisite, planned in `plans/cow-notifications.md` (owner, 2026-12-10).
    The customer gets the offer result over the existing customer SSE.
    Built: the Driver stream carries the offers, the customer feed carries a
    `COW_BOOKING` message on every booking change (plus the accepted van's
    position after each Driver reading, until arrival) with push copies; the
    apps read the booking again on each message. Phone push is not built.

## Not decided / outside code

- Real Aadhaar, PAN and DL uploads are a human policy (dummy files only until
  legal, consent and retention sign-off). No code gate.
- Maps provider: picked by the seniors (Google is the tentative pick). The
  plug is built (`src/maps`, migration `000102`): the backend calls the
  provider named in the backend-only provider setting, the `dummy` provider
  (straight line x 1.4 at 20 km/h) until the pick, and every answer names its
  provider. Each adapter says whether its terms allow storing a distance; a
  booking always freezes the slab and price and freezes the km only when
  allowed (rule 11). Reused answers (rule 28) stay in server memory only.
- The privacy policy must say that the customer's pin and van locations are
  sent to the maps provider (owner writes it before ROAMING goes live).
