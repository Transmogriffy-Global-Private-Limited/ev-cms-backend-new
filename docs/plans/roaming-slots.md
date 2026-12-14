# CoW ROAMING Scheduled Slots Plan

Status: direction decided by the owner on 2026-12-11. Nothing here is built.
Scheduled slots ship in **ROAMING v2**, after dynamic ROAMING v1 is live.
ROAMING v1 must keep the seams below so v2 adds code instead of rewriting
v1. ADR 0018 rule 5 ("now only") carries a note pointing here.

## Decided (2026-12-11)

- A slot is a **guaranteed arrival window** (for example 10:00 to 11:00). The
  customer gets a van, not a specific van, and no finish time. The system
  picks the van shortly before the window.
- Rejected: picking a specific van for a later time, and exact-time slots.
  Their battery, Driver, Zone and earlier job at that time are unknown.
- The detailed slot rules below are settled at v2, with real data.
- ROAMING v1 keeps seams S1 to S9.
- Confirmed by the company admins on 2026-12-14: slots are built after
  ROAMING v1 is live.

## Seams ROAMING v1 must keep

| # | Seam | Why v2 needs it |
|---|---|---|
| S1 | The booking (customer, car, address, quote, hold) and the van are separate rows. The van sits on an assignment row (offered, accepted, declined, timed out). v1 writes both on the same tap. | A slot booking exists with no van until the van is picked. Without S1, every rule that assumes a booking always has a van (rules 2, 8 to 13) is rewritten. |
| S2 | Frozen quote snapshot on the booking: per-kWh rate, F, M, km, the km source (van road route), GST. Later money steps (rule 11 en-route cancel, rule 14 hold, final bill) read the snapshot and never recompute. | v2 freezes M from the Zone-centre road km at booking; only the km source changes. |
| S3 | The ROAMING hold can be reduced, with its history kept. Today `wallet_holds` needs a `start_intent_id` and has a fixed amount (migration 000028); the ROAMING hold exists before any start intent, so v1 needs a new hold shape anyway. | v2 holds at booking with car capacity and shrinks the hold when the van is picked. |
| S4 | Booking `kind` (v1 allows only `NOW`, by CHECK) and nullable window start and end columns from day 1. | v2 relaxes the CHECK and fills the window; no table reshape. |
| S5 | The no-show clock start comes from one function. v1: the Arrived time. | v2: the later of Arrived and window start. |
| S6 | Van eligibility (rule 6) is one function used by the van list, the re-check on tap and manual assign. "Open booking" for `unit_busy` (rule 2) has one definition. | v2 adds the slot exclusions (van picked for a slot, shield) in one place. |
| S7 | Every timed step (2-minute offer timeout, no-show, auto-cancel) is run by a worker that claims due rows, not by timers inside a request. | The v2 van pick before the window is one more kind of due row. |
| S8 | API docs say clients must accept unknown booking and assignment status values. Booking responses carry `kind` and a nullable `window` from v1. | New v2 statuses do not break the customer app, Driver app, CPO frontend or CPO routes. |
| S9 | The van assignment row records how the van was given (v1: the customer's pick, or the office's manual assign, rule 9). | v2 gives vans in more ways; rules and reports tell them apart without a table reshape. |

S1, S2, S3 and S7 are needed by v1 in some form anyway; S4, S5, S8 and S9
are small additions (estimate, not measured).

## Not in v1

Slot count per Zone and window, the shield that hides vans from the dynamic
list before slots, the van-pick worker, Zone-centre pricing, slot reminders,
slot CPO settings.

## Proposal for v2 (not decided)

Starting point when v2 is planned; every value is a proposed CPO setting.

| # | Topic | Proposal |
|---|---|---|
| Q2 | Window length | 60 min, CPO 30 to 180 |
| Q3 | Horizon | 2 h to 2 days ahead |
| Q4 | Capacity | CPO-typed slot count per Zone per window, default 0 (off); no shift roster needed |
| Q5 | Office review when full | Off |
| Q6 | Van pick | At window start minus 45 min (CPO 30 to 120): nearest eligible idle van, full rule 6 checks then, 2-minute offer; office alert and manual assign at minus 30 min |
| Q7 | Shield | On, 120 min ahead, hides as many vans as unpicked slots due, nearest van to each slot first. With one van: no walk-up jobs for 2 h before a slot |
| Q8 | Price | Frozen at booking; M from Zone-centre road km; scheduled fee default Rs 0 |
| Q9 | Hold | At booking with car capacity; shrinks at van pick |
| Q10 | Cancel | Free until the Driver sets off; late-cancel fee after van pick default Rs 0 |
| Q11 | CPO fails | Free cancel any time; auto-cancel free at window close; no credit |
| Q12 | Driver shift | Shift end at least window end + 60 min |

Why it is hard (keep in mind for v2): charge time is unknown (no battery %
asked, rule 5); ETA has no traffic (rule 28); van battery drains with each
earlier job; Drivers start duty themselves (no roster); M depends on the van
that comes; the launch fleet is one van, so slots and walk-up jobs compete
for it fully.

ADR 0018 rules a v2 adoption would change: 2, 5, 6 to 14, 25 to 28 (not used
for slots), 31 (slot reminders), and Term M.
