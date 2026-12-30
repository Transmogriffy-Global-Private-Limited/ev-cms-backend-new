# CoW Notifications Plan

Status: approved by the owner on 2026-12-10 (questions Q1 to Q25 answered);
the notification core, Driver live stream and reminders are built
(2026-12-14). Phone push goes behind one Go interface so the provider can
change. Firebase (FCM) is not decided yet; only phone push waits for it.

![Notification flow](cow-notifications-flow.svg)

## Today

- Built (2026-12-30): the notification centre. Topics with CPO rules and
  personal switches (`src/notify`, `src/notifysettings`), the Driver inbox,
  charge finished, charge stopped and low balance messages (C9), messages a CPO
  writes to customer groups (`src/broadcast`), the office bell list with
  problem checker, email and daily summary (`src/office`), a CPO's own mailbox
  (`src/cpomailbox`) and browser pop-ups for staff (`src/webpush`). The CPO
  routes on top of them are not built yet. Where this page says office alerts
  are stream-only, this replaces it.

- Built (2026-12-14): `src/notify` (`Publish` inside the business
  transaction, catalogue of message types), the Driver live stream
  `GET /api/v1/driver/realtime/stream`, messages D9 to D15, D17, D18, O5 and
  O9 (as `driver.*` and `cow.*` events, see
  `contracts/realtime/operational-events.md`), the 15-minute shift-end
  warning and the 30-minute stale reminders in the duty-limit worker
  (migration `000100`). Customer feeds are an allow-list (migration `000099`),
  so none of these reach customers.
- Push copies: a message meant as a push message is sent on the Driver
  stream a second time as a `push` frame (title and one line). Phone push
  (device tokens, push outbox, Firebase sender) is not built; when it is,
  push copies go to phones instead of the stream.
- Van charge on FIXED listings (F1) is built: see
  `contracts/api/cow-fixed-charging.md` "Van charge (customer)".
- Not built: phone push, and the ROAMING
  messages (built with the ROAMING slices; their catalogue rows exist and
  write nothing until van booking exists).
- Van battery is typed by the Driver or staff (`cow_unit_telemetry`); there is
  no automatic battery source. GPS is posted by the Driver app.

## Design

- Every CoW change that someone must hear about calls `notify.Publish(tx,
  notice)` inside its own transaction. It only inserts an operational event;
  no network call runs inside the business transaction. Each catalogue row
  lists everything the message needs; a message whose needs are not all in
  place is not written at all (nothing is queued for later).
- **SSE, app open.** Driver stream for the Driver's own messages; customers
  and staff keep their streams (staff see every CoW message).
- **Push, app closed (not built).** An outbox worker would send each push
  copy to the recipient's registered devices through
  `PushSender.Send(ctx, message) -> result` (sent, token dead = delete it,
  retry later), FCM HTTP v1 with a service-account key (iPhones through APNs
  once an Apple Developer APNs key is uploaded to Firebase).
  `notification_devices` (one row per signed-in app install, tied to its
  auth session, deleted on logout, revoke, expiry or a dead token) and a
  `notification_outbox` (recipient, type, ids, title, body, priority,
  collapse key, expiry, status, attempts, next try, last error), modelled on
  `mail_outbox`.
- **REST is the truth.** A message carries the event type, ids and a title
  plus one line in English. Never money, addresses, phone numbers or text
  typed by staff.
- **Offers.** High priority, expiry = seconds left on the 2-minute offer, a
  collapse key per booking so "withdrawn" replaces "new offer". Accepting
  re-checks the offer on the server. On Android the on-duty foreground
  service (ADR 0018 rule 29) can keep SSE open; on iPhone push is the main
  path.
- **Office alerts** go through the CPO staff stream only: no staff push or
  email in v1. An alert list or acknowledge route would be CPO-side (CPO API
  developer).
- One TransEV Firebase project for all CPOs; key file on VPS2, path in env.
  Per-CPO keys only if white-label apps get their own Firebase.

## Catalogue

Phase: **P** = before ROAMING (slices N1 to N3, F1), **R** = inside the
ROAMING slices, **L** = later.

### Driver

| # | Notification | Trigger | Channel | Phase |
| --- | --- | --- | --- | --- |
| D1 | New ROAMING offer, 2 minutes to answer | Customer taps the van (rule 8) | Push high priority, expires with the offer + SSE | R |
| D2 | Offer withdrawn | Customer cancelled or offer timed out | Push (replaces D1) + SSE | R |
| D3 | Booking cancelled by the customer | Rules 11, 13 | Push + SSE | R |
| D4 | Office assigned, reassigned or removed a booking | Rule 9 | Push + SSE | R |
| D5 | Booking closed | Booking resolves | SSE | R |
| D6 | Van charge below G1 | Rule 6 | Push + SSE | R |
| D7 | Location off in ROAMING | No GPS for 5 minutes (rule 29) | Push, repeats every 5 minutes | R |
| D8 | Start the shift above 80% | Rule 30 | Duty-start response, no push | R |
| D9 | Shift ended by the office | Staff end-duty | Push + SSE | P |
| D10 | Shift ended at its time limit; warning 15 minutes before | Duty-limit worker | Push + SSE | P |
| D11 | Account suspended or reinstated | Staff action | Push + SSE | P |
| D12 | Unit assigned or taken off | Staff action | Push + SSE | P |
| D13 | Unit Zone or mode changed, MAINTENANCE, retired | Staff action | Push + SSE | P |
| D14 | Mode switch turned on or off | Staff toggle | SSE | P |
| D15 | FIXED spot set or cleared by the office | Staff action | SSE | P |
| D17 | Update your van charge | On duty, no battery reading from any source for 30 minutes; in ROAMING a warning at 25 minutes ("update within 5 minutes or you stop getting requests") | Push + SSE, every 30 minutes while stale | P |
| D18 | Your location is missing | On duty, no position from any source for 30 minutes (ROAMING uses D7) | Push + SSE, every 30 minutes while stale | P |
| D19 | Enter the van charge before charging | A ROAMING booking's session starts | Push + SSE, battery only | R |
| D20 | Enter the van charge after charging | A ROAMING booking resolves after charging happened | Push + SSE, battery only | R |

Reminders D17 and D18 fire only when no reading arrived, so an automatic
feed (GPS today, a battery feed later) suppresses them with no code change.
They stop when the shift ends. Thresholds stay the fixed 30 minutes of
`cow-unit-telemetry.md`; ROAMING location uses rule 29's CPO setting.

### Customer

| # | Notification | Trigger | Channel | Phase |
| --- | --- | --- | --- | --- |
| C1 | Driver accepted (name, call button) | Rule 27 | SSE + push | R |
| C2 | Driver declined or did not answer | Rule 8 | SSE + push | R |
| C3 | Driver cancelled | Rule 9 | SSE + push | R |
| C4 | Driver arrived | Rule 12 | Push + SSE | R |
| C5 | Waiting for you: a no-show costs the minimum | Rules 12, 13 | Push | R |
| C6 | Charging started, stopped, faulted | Session events | Existing SSE + push on stop and fault | R |
| C7 | Booking closed, invoice ready | Rule 17 | Push + SSE | R |
| C8 | Booking cancelled by the office | Rule 9 | Push + SSE | R |
| C9 | Hub or FIXED charging finished, auto-closed, wallet negative | Any charger | Push | L (with customer inbox) |

### Office (CPO staff stream)

| # | Notification | Phase |
| --- | --- | --- |
| O1 | Van picked, offer accepted, declined, timed out (logged per Driver) | R |
| O2 | Customer gave up with no van accepted | R |
| O3 | Driver cancelled, no-show, cannot charge | R |
| O4 | Van charge below G1 | R |
| O5 | Stale charge or location, any mode (D17, D18) | P |
| O6 | Van moved before "cable stowed" | R |
| O7 | Booking closed as a fault after 3 failed starts | R |
| O8 | Maps free quota at 80% | R |
| O9 | Driver started or ended a shift, switched mode, set a FIXED spot | P |
| O10 | (Dropped: Driver applications were removed on 2026-12-11; CPO staff create Drivers.) | - |
| O11 | 3 missed offers in a row: log only, no alert (rule 9) | R |
| O12 | Session auto-closed as stuck | L |

## Van charge on FIXED listings (slice F1, built)

- The nearby FIXED list adds `charge` (`usable_kwh` = latest kWh x (1 minus
  the 10% loss factor), `percent`, `observed_at`, `stale`). Display only: no
  filter, no sort.
- A van with no battery reading or one older than 30 minutes is not listed.
- The QR view adds `charge` (null when none). A stale reading shows
  `stale: true` with no numbers ("charge not updated"). Starts by QR are not
  blocked: the FIXED start gate is unchanged.
- The loss factor is a fixed 10% constant until the ROAMING slice makes it a
  CPO setting. No migration, no new route.

## ROAMING rule added (owner, 2026-12-10)

A van with no battery reading for 30 minutes is hidden from the ROAMING list
(no booking requests). Recorded in ADR 0018 rule 6.

## Prerequisites

| # | Prerequisite | Status |
| --- | --- | --- |
| P1 | Customer feed must not receive Driver or staff events | Built (migration `000099`) |
| P2 | Firebase decision | Not decided; blocks only phone push |
| P3 | Apple Developer Program (USD 99 a year, INR price shown only in the Apple Developer app) | Not in place; needed only for iPhone push |
| P4 | App work: keep the Driver stream open, show `push` frames, later register tokens and handle taps | Owner passes the contract and client guide to the app developer |
| P5 | Worker framework (outbox, heartbeat, expected workers) | In place |
| P6 | Driver auth sessions to tie devices to | In place; a suspended Driver keeps the session, so the stream shows the suspension |
| P7 | FCM service-account key on VPS2 | Not in place; with phone push |
| P8 | VPS2 reaches `fcm.googleapis.com` and `oauth2.googleapis.com` | Not verified; with phone push |
| P9 | SSE through Caddy on VPS2 | In place for customer and staff streams; Driver stream to check after deploy |
| P10 | ROAMING booking flow | Not built; only phase R depends on it |

## Slices

1. **F1** van charge on FIXED listings (built, no migration, operations unchanged).
2. **N1** event scope (built, migration `000099`).
3. **N2 + N3** notification core, Driver live stream with push copies,
   existing Driver and office messages, shift-end warning and stale
   reminders (built, migration `000100`, 365 operations).
4. **Phone push**: device tokens and token routes, push outbox and worker,
   `FCMSender`; after the Firebase decision, then a real Android test.
5. **ROAMING**: D1 to D8, D19, D20, C1 to C8, O1 to O4, O6 to O8, customer
   push-token routes.

## Regression risks

| # | Risk | Guard |
| --- | --- | --- |
| R1 | Driver or staff events leak into customer streams | N1 allow-list; test that Driver-scoped and staff-only events never reach `ListCustomer` (the live-session and charger streams already filter by type) |
| R2 | Customers lose charger and connector live updates | Test they still arrive exactly as before |
| R3 | Chargeability refreshes on CoW events | Intended (owner, 2026-12-14): it only re-checks and sends a picture when something changed |
| R4 | A business action fails because notifying failed | `Publish` only inserts rows; sending is in the worker |
| R5 | Duplicate or late pushes | At-least-once; collapse key, expiry, app reloads REST |
| R6 | Push to a logged-out phone | Device row deleted with its session |
| R7 | CPO staff stream changes | Additive event types only |
| R8 | Event table growth | Same retention as today |
| R9 | Deploy without a push provider fails | Push copies travel on the Driver stream until phone push is built |
| R10 | Database load from Driver SSE polling | Same as customer streams; 1 van at launch |
| R11 | FIXED vans vanish from the customer list after F1 | Expected (owner decision): vans need a battery reading at most 30 minutes old; tell Drivers before deploy |

Manual checks after each slice: customer live session and chargeability
screens still update on a Hub charger; CPO live sessions still update; a
customer stream shows no `cow.*` or `driver.*` event during a staff Driver
action; a staff end-duty shows `driver.duty_ended` and a `push` frame on the
Driver stream; a van with no charge reading for 30 minutes on duty brings a
reminder. With phone push: Driver logout removes the device.

## Decisions (owner, 2026-12-10)

Q1 CoW only now (C9 later). Q2 build N1 to N3 before Firebase (push
copies over the Driver stream, owner 2026-12-14). Q3 one TransEV Firebase project. Q4 wire existing Driver events
before ROAMING. Q5 D16 push only (D16 dropped 2026-12-11: Driver
applications were removed, ADR 0019). Q6 title and one line, English, no money,
address or phone. Q7 customer pushes with ROAMING. Q8 office via staff stream
only. Q9 missed offers logged only. Q10 15-minute shift-end warning. Q11 no
stored inbox for Drivers. Q12 contract and client guide for the app
developer. Q13 no mute settings. Q14 no SMS fallback. Q15 reminders every 30
minutes while stale (ROAMING location every 5). Q16 fixed 30-minute stale
rule. Q17 stale battery hides a van from the ROAMING list. Q18 the
after-charging prompt only when charging happened, battery only. Q19
charging prompts for ROAMING bookings only. Q20 office sees stale charge and
location. Q21 ROAMING warning at 25 minutes. Q22 FIXED customers see usable
kWh after loss, percent and age. Q23 stale FIXED vans hidden from the list;
QR view shows "charge not updated", starts not blocked. Q24 charge display
only. Q25 order F1, N1, N2, N3, then N4.
