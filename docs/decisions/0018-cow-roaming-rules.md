# ADR 0018: CoW ROAMING Booking, Dispatch, Charging and Settlement Rules

Status: Accepted by the owner on 2026-12-07. Not built yet: ROAMING code
starts after CoW slice 11b. Values marked "CPO setting" are typed in by the
CPO. Never invent slab, fee or tax values.

## Terms

- **F**: the Zone's ROAMING transport fee plus visit fee.
- **M**: the minimum charge from the Zone's distance slab for the straight-line
  km from the Unit to the service address. The customer pays at least M once
  charging happens.
- **B**: the safety buffer from the Roaming policy.
- **Booking**: one customer request, paid once when it resolves, that may span
  several charging sessions.

## Already decided before this ADR (still in force)

- One debit per booking: the wallet is held at booking and debited once when
  the booking resolves. GST comes from the Zone, never the customer address.
  Distances are straight lines, with no map routing.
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
   not block. Built in the service layer (`src/cowfleet/unit_busy.go`); the
   open-booking part joins it with ROAMING bookings.
3. A Driver may switch their own assigned Unit's mode (never its Zone) only
   when CPO staff turned on a per-Driver toggle. The toggle is off by default.
   The rule 2 check and the Zone-ready check apply. This is its own slice after
   11b, and it needs a driver actor in `cow_unit_history`.
4. Mode minutes are the on-duty minutes while the Unit is in that mode, taken
   from duty shifts plus `cow_unit_history`. They are advisory only.

Note (slice 11b, owner 2026-12-08, not a numbered rule): the Driver marks
where a FIXED Unit stands (point inside the Zone, label); CPO staff may set or
clear it as backup and an office spot wins. It is display only and never
changes the FIXED start gate. It ends with the duty shift, a Zone or mode
change, Zone or Driver unassign, MAINTENANCE or retire. The Driver app posts
GPS at least every 30 minutes on duty. See `contracts/api/cow-fixed-charging.md`.

## Quote, booking and dispatch

5. The ₹ limit is all-in: F + charging + GST. A booking is refused if
   ₹ < F + M + GST. ROAMING offers no TIME limit, so every ROAMING cap is a
   Wh cap.
6. Dispatch is automatic and Uber-like. Once the customer books, the system
   offers the job to every eligible Unit in the booking's Zone, and the first
   Driver to accept gets it. A Unit is eligible when:
   - it is in ROAMING mode,
   - its Driver is on duty,
   - its GPS is fresh,
   - its connector matches the customer's declared vehicle,
   - it has no other job, and
   - its battery is at least the larger of the CPO minimum kWh (if set) and
     the kWh to deliver M plus a margin. With no CPO minimum, only M's kWh plus
     the margin applies.
7. If no Unit is eligible at quote time, the quote says "no van available" and
   no booking is made.
8. If nobody accepts within the offer time (CPO setting), the booking is
   cancelled free and the hold released.
9. CPO staff keep a manual assign and reassign override. A Driver who declines
   or ignores an offer gets no penalty. A Driver cancel re-broadcasts the job
   automatically.

## Arrival, cancel and no-show

10. A customer cancel before a Driver accepted or set off is free, and the
    whole hold is released.
11. En-route cancel: the distance is straight-line from the Unit's position
    frozen at dispatch to the Driver's last reading since dispatch, however
    old. The customer pays that distance's slab minimum (plus F if the Zone
    flag says so), capped at the booked M. With no reading since dispatch the
    proven distance is 0 km, which bills the first slab.
12. "Driver reached": the Driver taps Arrived, and it counts only if a GPS
    reading at most 2 minutes old is inside the arrival geofence. After the
    no-show wait, a no-show also needs a fresh reading still inside the
    geofence.
13. No-show, and cannot charge for a customer-side reason (wrong vehicle or
    connector declared, car already full on arrival): the customer pays M,
    plus F if the Zone's no-show flag is on. Cannot charge for a CPO-side
    reason (charger fault, incompatible Unit sent): ₹0.

## Charging and restart

14. Each start is capped at the booking budget minus the Wh already delivered
    in the booking, through the normal HAL start (`energy_limit_wh`, no HAL
    contract change).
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

## Money

17. A normal close bills F + the larger of M and the metered energy, plus GST,
    debited once. Holds are released the moment a booking resolves.
18. Session settlement in CMS (`settleCompletedSession`) skips its own
    per-session debit for sessions owned by a booking (`charging_owner` =
    ROAMING_BOOKING), and the booking debits once. This is CMS billing code;
    HAL and the HAL fact contract are unchanged.
19. **Overshoot, for all charging (Hub, FIXED and ROAMING):** the actual metered
    amount is debited even past the hold, and the wallet may go negative. This
    replaces the old RECONCILIATION_REQUIRED outcome for over-hold settlement.
    A negative wallet blocks new starts until topped up. Built as one full
    debit per session (no separate overshoot row), recorded in the charging
    trace (hold and overshoot amounts); invoices are unchanged. Meter sanity
    guard: above the hold, energy over the charger's `max_power_kw` x session
    hours x 1.10 is not debited and stays RECONCILIATION_REQUIRED (no check
    when `max_power_kw` is 0).
20. No GST on fees charged when no energy was supplied (no-show, cancel). The
    CA must confirm this before go-live.

## Stuck sessions (all chargers)

21. A session with no HAL fact for the stuck timeout is auto-closed: billed on
    the last accepted meter value, with an audit reason. The timeout is a CPO
    setting with a default of 30 minutes, allowed range 10 to 240. The customer
    or CPO staff can also close one by hand.
22. When the charger comes back, the stop is retried. If no power flowed after
    the close, nothing more happens. Otherwise the late completion is deduped
    and the extra energy is billed per rule 19.
    Built and live (owner decisions in
    `docs/work/archive/WI-20261208-stuck-session-close.md`): auto-close only
    when HAL's connection fact says `OFFLINE` and HAL answered a stop request;
    the CPO timeout applies live to running sessions; the session ends at the
    last accepted meter reading's time; CMS polls HAL for 7 days for the
    charger's end; the late extra is its own wallet debit (the issued invoice
    is unchanged), a lower late meter is not refunded. Customer close after 10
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
    rule was never built and is dropped. Known gap (follow-up 1.3b): after
    `OCPP_REJECTED`, a later CMS stop is still never sent.
24. **One open session per customer account (owner, 2026-12-07), all
    chargers:** a customer with an open start or session (including one
    awaiting reconciliation) cannot start another on any connector
    (`409 charging_session_already_open`; chargeability shows
    `CUSTOMER_SESSION_OPEN`). A same-connector retry still returns the
    existing start. Stuck rows are cleared by rule 21.

## Not decided / outside code

- Real Aadhaar, PAN and DL uploads are a human policy (dummy files only until
  legal, consent and retention sign-off). No code gate.
- Stuck close needs its own slice plan (prerequisites, touchpoints,
  regressions) before code.
