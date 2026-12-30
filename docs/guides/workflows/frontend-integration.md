# Frontend Integration Rules

How any client of this backend must behave: the SuperAdmin portal, the CPO
portal, the customer User App and the CoW Driver app. This guide holds the
rules that are not visible from a schema. Exact routes, fields and status codes
are in `docs/contracts/openapi/openapi.yaml` (served at `/openapi.yaml`, with
Swagger at `/docs/` when `API_DOCS_ENABLED=true`) and
`docs/contracts/api/administrative-http-api.md`. Build client types from
OpenAPI; do not maintain a separate frontend schema.

## 1. Base URL and environment

- Configure one API origin per environment (scheme, host, optional port, no
  trailing slash, no path). The shared API base is `<origin>/api/v1`, appended
  exactly once; each surface adds its group: `/platform`, `/cpo`, `/app`,
  `/driver`, `/auth`.
- Shared development: `https://dev-evcmsnew.transev.site`. Local backend:
  `http://127.0.0.1:8080` (the server's `0.0.0.0` listen address is not a
  browser URL). No production hostname is defined in this repository; it comes
  from deployment configuration and must never be guessed.
- Require HTTPS outside loopback. Never accept an API origin from a query
  parameter.

## 2. Sessions, planes and headers

| Client | Login scope | Headers on protected calls | Must never |
| --- | --- | --- | --- |
| SuperAdmin | `PLATFORM` | `Authorization: Bearer` | send `X-CPO-App-ID`, call `/cpo/*` or `/app/*` |
| CPO portal | `CPO` | `Authorization: Bearer` + `X-CPO-App-ID` | send a CPO UUID, call `/platform/*` |
| User App | customer | `Authorization: Bearer` + `X-CPO-App-ID` (on every `/app` call, including signup, login, refresh and recovery) | send a CPO or customer ID to select ownership, call HAL |
| Driver app | Driver | `Authorization: Bearer` + `X-CPO-App-ID` | act for a Unit it is not assigned to |

- SuperAdmin login body: `{"email","password","scope":"PLATFORM"}`.
  Send `scope: "PLATFORM"`; omit `cpo_id`. PLATFORM login rejects any
  `X-CPO-App-ID` header, even an empty one. After login, `/auth/me` must report
  `scope === "PLATFORM"`; otherwise clear the session.
- CPO login body: `{"email","password","scope":"CPO"}` with
  `X-CPO-App-ID: <cpo-app-id>`. The app ID selects the CPO; the user's active
  membership there grants authority. Unknown app ID, inactive CPO or
  membership, non-member and bad password all return `invalid_credentials`;
  do not distinguish them in copy. OTP verify/resend and refresh cannot switch
  the CPO. Bootstrap with `/auth/me` (`scope: "CPO"`, active CPO and
  membership, current `cpo_app_id`) and gate navigation on
  `GET /api/v1/cpo/access/me` `effective_permissions`, never on the role name.
  Explicit `DENY` wins; an `ALLOW` can grant a capability to a lower role.
- `X-CPO-App-ID` is public routing metadata, not a secret or a grant. A CPO can
  have its dummy app ID replaced by its live one; treat it as deploy-time
  configuration. The SuperAdmin can view and rotate it but never sends it.
- A User App account is one CPO-local `customers` row; the same email under two
  CPO apps is two separate accounts with separate wallets and sessions.
- **A SuperAdmin is not a CPO ADMIN** and cannot impersonate one. A platform CPO
  detail link is not an "open tenant dashboard" link. API clients, token state,
  route guards, navigation and caches stay separate per plane even if UI
  components are shared.

## 3. Login, OTP, refresh and recovery

- Login returns `202` with a challenge ID and timestamps. That proves the
  challenge and its encrypted mail job committed, not that email was delivered.
  `invalid_credentials` and `invalid_challenge` are deliberately generic.
- OTP codes are six ASCII digits. A resend returns a new challenge ID that
  invalidates the old one: replace the whole challenge state and drive resend
  timers from the returned `resend_available_at`.
- Refresh tokens rotate and are one-time; reuse revokes the session. Run one
  refresh at a time (shared promise), replace access and refresh tokens in one
  atomic update, retry a request rejected with `401` at most once after
  refresh, and clear everything on `invalid_refresh_token`. Coordinate tabs
  that share a refresh token. Refresh proactively before expiry and also on
  focus.
- `must_change_password` (temporary password): a CPO session can use only account
  password and session operations until it is changed. A PLATFORM session keeps
  working, so show a SuperAdmin a reminder and never block the portal on it.
- `logout` revokes the current session; `logout-all` and password
  change/reset revoke every session of that identity, across PLATFORM and CPO
  scopes. Return to login afterwards.
- Password recovery: `forgot` always returns the same generic acknowledgement.
  The reset email carries a recovery ID and code; the reset screen must
  collect the recovery ID, code, and new password and send them to `reset`.
  Malformed, expired, consumed and wrong-code inputs are all
  `invalid_challenge`.
- Signup, login OTP and password recovery are separate state machines in the
  User App even though their payloads look alike.
- Storage: keep access tokens in memory where possible; prefer OS-protected
  storage for refresh tokens on mobile. Never put tokens, OTPs, recovery IDs or
  app IDs in URLs, logs, analytics, crash reports or query caches.

## 4. Requests, responses and errors

- Bodies are exactly one JSON object with `Content-Type: application/json`,
  at most 32 KiB; unknown fields and trailing JSON values are rejected. Send
  `Accept: application/json` (except SSE) and `credentials: "omit"`: the API
  uses bearer headers, not cookies.
- UUIDs are strings, times are UTC RFC3339 (format them in the user's locale),
  money and decimals are exact strings (keep them as strings until a decimal
  library), optional fields are omitted rather than `null`, empty collections
  are `[]`, and `204` has no body.
- Every failure is `{"error":{"code","message"}}`. Branch on `code`; the
  message is safe to show but is not a parsing contract. Keep the response's
  `X-Request-ID` as a copyable support reference, without the request body.
- Typical handling: `400 invalid_*` maps to the field and is never resent
  unchanged; `401` gets one coordinated refresh; `403` (including
  `password_change_required` and app-ID mismatch) stops the action and
  re-bootstraps `/auth/me` and `/cpo/access/me`; a tenant-owned `404` shows one
  neutral "unavailable" state that does not reveal whether the ID exists in
  another tenant; `409` keeps the form and explains the specific conflict;
  `429`/`503` stop automatic retries (no `Retry-After` is sent); `500` or a
  network loss leaves the outcome unknown.
- Lists use keyset cursors. Keep each cursor paired with its filters and sort,
  send paired cursor fields together, and reset the cursor whenever a filter
  changes.

## 5. Mutations, idempotency and caching

- GET is always safe to retry. Do not let a query library retry POST, PUT,
  PATCH or DELETE automatically.
- After a timeout or lost response, read the authoritative resource (or replay,
  or audit) before deciding to submit again.
- Routes that take an idempotency key: customer wallet recharge orders
  (`Idempotency-Key`), CPO charger operations (`Idempotency-Key`, at most 128
  characters) and manual subscription commands (`idempotency_key`). Reuse the
  same key only for the same payload; a different payload returns
  `409 idempotency_conflict`. Do not mint a new key until a GET proves the first
  command did not commit (exception: a recharge order that failed with
  `502 payment_provider_unavailable` needs a new key).
- Use a mutation's returned resource as the new view state; realtime events
  only invalidate caches.
- Disable a submit button while its command is in flight. Ask for a reason and
  confirm the target before destructive or recovery actions (CPO lifecycle,
  admin replacement, onboarding resend, session revocation).

## 6. Realtime (SSE)

All streams are authenticated SSE over one ordinary GET. Native `EventSource`
cannot send the bearer and app-ID headers, so
**use `fetch()` streaming, not native `EventSource`**,
and never put a token in the stream URL. DevTools shows a healthy stream as
pending. Heartbeats revalidate the session; the
stream closes on logout, revocation, expiry, scope or app-ID mismatch, or
shutdown. A closed stream is not proof that a command failed. Reconnect with
bounded exponential backoff plus jitter, and abort and reconnect after a token
refresh. Share one connection per stream type across the app.

**Invalidation streams** (platform events, CPO operational events, customer
operational events): REST and PostgreSQL are authoritative.

1. Load REST state and the last processed event ID for this origin and user.
2. Replay `GET .../events?after_id=<cursor>` until `has_more=false`.
3. Open the stream with that cursor (`after_id` query wins; otherwise
   `Last-Event-ID`).
4. Delivery is at least once: skip IDs already handled, refetch the REST
   resource named by `resource_type`/`resource_id`, and persist the cursor
   only after the refetch succeeds. Never merge event `data` into a resource,
   increment meters or compute bills from it.
5. On `409 realtime_cursor_expired`, drop the cursor, reload every visible
   REST snapshot, then reconnect without it.

**Full-snapshot streams** (CPO and customer live-session tables, customer
charger chargeability and selected-charger availability): each `snapshot` or
later frame is the complete current projection. Replace the state with the
frame; do not merge or refetch per row. A reconnect starts with a fresh
snapshot, so no cursor is stored. Live `projected_amount` is computed by the
CMS at the frame's `as_of` and is not the final bill.

**CPO charging trace stream:** the SSE `id` is the CMS ingestion sequence used
only for resume (`after` or `Last-Event-ID`); deduplicate by event `id` and
display ordered by `(occurred_at, id)`. Draw only the declared
`source -> target` arrows across fixed `APP | CMS | HAL | CHARGER` lanes; never
infer arrows from timing or correlation IDs. `404 charging_trace_not_found`
means no diagnostic evidence is retained, not a session error.

## 7. Charging, live state and money

- The browser is never authoritative for charging. Render the server's
  `can_charge` and `chargeability_reason` exactly; do not rebuild them from
  availability, wallet or status. `can_charge=true` is not a reservation: the
  start route rechecks every gate under locks.
- Keep distinct reasons distinct: `CHARGER_OFFLINE` differs from
  `CHARGER_STATE_UNKNOWN`, `CHARGER_STALE`, `CONNECTOR_STATE_UNKNOWN` and
  `CONNECTOR_STALE`. `STALE` means the CMS has not heard from the HAL recently,
  not that the charger is offline. Energy, meter and SoC freshness are
  independent; never show stale data as current.
- Customer prices and taxes come from the server. Tariff precedence is
  UserGroup, then Charger, then Hub, chosen by the server at `effective_at`.
  Display energy as per kWh, time as per minute and sessions as per session.
  There is no idle-fee billing; do not offer idle-fee controls or bill from
  session duration.
- CPO wallet admission: a start is refused below `wallet_min_balance`
  (`409 wallet_minimum_balance_not_met`); affordability then uses
  `wallet_balance - wallet_buffer_min_balance`
  (`409 insufficient_wallet_balance` when nothing usable remains).
- Wallet balance can be negative (`"-80.00"`): a session that cost more than
  its hold is debited in full. Show it as money owed; `minimum_recharge_amount`
  already includes it, and starts answer `409 wallet_minimum_balance_not_met`
  (chargeability `WALLET_MINIMUM_BALANCE_NOT_MET`) until a recharge clears it.
  Parse `balance` as a signed decimal.
- One open charging session per customer account (Hub and CoW). While the
  account has a start or session open, other connectors show
  `can_charge: false` with `CUSTOMER_SESSION_OPEN`, and a start there answers
  `409 charging_session_already_open`. Send the customer to their live session
  instead. A retry on the same connector still returns the existing start.
- While the customer has an open van booking, every connector shows
  `can_charge: false` with `CUSTOMER_BOOKING_OPEN` and a start answers
  `409 roaming_booking_open` (on any charger, online or not). Send the
  customer to their booking. A charge that belongs to a booking shows
  `settlement_status: "BOOKING"` when it ends: it is paid once with the
  booking, not on its own.
- Stuck sessions: a session whose charger is offline and silent for the CPO's
  timeout (default 30 minutes) is closed by the server and settled on its last
  meter reading. The app may offer "Close session"
  (`POST /api/v1/app/charging-sessions/{id}/close`) for an open session; the
  server allows it only after 10 minutes with nothing from the charger.
  `409 session_not_closable` means the charger is still reporting, so use
  Stop; `503 hal_unavailable` means nothing was closed, try again later. For a
  CPO staff close the same code means the close is saved and finishes by
  itself: show the message as it is, no retry needed. A session with a `close` object ended before the charger
  confirmed; when `close.late_status` is `BILLED`, show `close.late_amount` as
  a separate charge for energy delivered after the close, with its GST debit
  note from `debit_notes` (`GET /api/v1/app/charging-sessions/{id}/debit-notes/{debit_note_id}`
  when its `status` is READY; for a van booking `bill.debit_notes` and
  `GET /api/v1/app/cow/roaming/bookings/{booking_id}/debit-notes/{debit_note_id}`).
  Money the operator gave back for a charge or van booking has a GST credit
  note in `credit_notes` (`bill.credit_notes` for a booking), downloaded the
  same way from `.../credit-notes/{credit_note_id}`; the money is already in
  the wallet, so no action is needed.
  The inbox message `customer.extra_charged` (`CHARGING_SESSION`) or
  `cow.booking_extra_charged` (`COW_BOOKING`) opens that charge or booking.
  The invoice itself does not change. The server also allows "Close session" 10 minutes
  after a stop the charger accepted when its meter stopped rising and its
  connector no longer shows a charge.
- Charger not stopping: a session with a `stop_ignored` object is one whose
  charger accepted the stop but kept charging. Keep showing it as stopping,
  tell the customer the charger is not responding and that they are not
  charged after `billed_until` (the amount stays at that point), and suggest
  unplugging. The session ends by itself when the charger reports its end or
  the session is closed.
- Charger operations (reset, unlock, availability, clear cache, trigger
  message, configuration) are typed CPO commands with an idempotency key.
  Store the returned operation ID and poll its detail; `PERSISTED`,
  `DISPATCH_CLAIMED`, `DELIVERY_ATTEMPTED`, `HAL_ACCEPTED` and
  `RECONCILIATION_REQUIRED` are not success, and `OCPP_CONFIRMED` is not proof
  of a physical effect.
- CoW: hide the app's CoW section unless `GET /api/v1/app/cow/availability`
  says `available: true`. When a scanned charger answers `404` on
  `/api/v1/app/chargers/{id}`, try `/api/v1/app/cow/chargers/{id}` (CoW Fixed
  charging); see `docs/contracts/api/cow-fixed-charging.md`.
- CoW nearby FIXED vans (customer app): `GET /api/v1/app/cow/fixed-units`
  with the customer's `lat` and `lng` (both required). Show `location` on the
  map and the `spot` label when present; when `spot.away` is true say the van
  is away from its usual spot. A `404 cow_not_available` means hide the
  section. Items with `charger.can_charge: false` are busy or offline: show
  them, but do not offer a start. Show `charge.usable_kwh` and
  `charge.percent` on each van (always present and fresh in this list).
- CoW QR view `charge`: null means no reading (show nothing); `stale: true`
  means show "charge not updated". It never blocks a start.
- CoW van booking (customer app; `docs/contracts/api/cow-roaming-booking.md`):
  list vans with `POST /api/v1/app/cow/roaming/searches` (car + address, or
  `booking_id` to pick again); call it again for every sort, filter or page
  change (the server reuses its recent answer). Send the request with
  `POST /api/v1/app/cow/roaming/bookings` `{search_id, unit_ids}` and a new
  random `Idempotency-Key` per tap (reuse it only to retry that tap); one van
  or up to `max_vans_per_request` vans at once. Draw the booking screen only
  from `GET /api/v1/app/cow/roaming/bookings/current` (on start, resume, feed
  reconnect and every `COW_BOOKING` feed message except
  `cow.booking_van_location`, which only moves the van on the map). Offer the
  buttons in `allowed_actions`; send the booking `version` on pick again and
  cancel; on `409 booking_changed` read the booking again. Show `code` to the
  customer after accept ("read this code to your Driver"). On `409
  quote_changed`, `van_just_taken` or `search_expired` search again; on `409
  wallet_top_up_needed` offer a top-up. Show prices as "total (base + GST%)".
  Cancel after the van set off costs money: show `cancel_fee` ("up to" when
  `cancel_fee_is_max`) and, when it is above 0.00, send it back as
  `accept_fee`. On `409 cancel_fee_changed` read the booking again, show the
  new fee and ask the customer again; never retry by yourself. After close,
  show `bill` (total, base, GST; PENDING means "working out the fee", a
  minute or so); download the invoice from
  `GET /api/v1/app/cow/roaming/bookings/{booking_id}/invoice` when
  `bill.invoice.status` is READY (`409 invoice_pending` before). Past
  bookings: `GET /api/v1/app/cow/roaming/bookings` (20 a page, cursor
  `before` + `before_id`). Wallet history rows of a booking carry
  `roaming_booking_id`. Every charge or booking row of the wallet history
  has `site` (`kind` HUB, COW_FIXED or COW_ROAMING, with the hub or Zone
  name): show it as "where" on the row; top-ups have none. On
  `cow.booking_office_cancelled` (the operator cancelled; nothing to pay)
  read the booking and show that it closed. The office can also move an
  accepted booking to another van: the booking goes back to OFFERED and the
  code is removed until the new van accepts. While charging, show `charging` (energy so far,
  `restart_until` between charges); when `allowed_actions` has `stop_charge`
  stop with the normal charging stop route and `charging.running.session_id`.
  Cancel is not offered while a charge runs.
- CoW Driver app van booking: on `driver.roaming_offer` (and on start, resume
  and stream reconnect) read `GET /api/v1/driver/roaming/current` and show the
  request with a 2-minute countdown to `expires_at`; accept or decline
  (reason optional) by `offer_id`. `409 offer_expired` means the request is
  gone (timed out, withdrawn or another van took it). After accepting, the
  `job` shows the address, pin and customer phone; give it back with
  `POST /api/v1/driver/roaming/bookings/{booking_id}/release` if the Driver
  cannot come (allowed until charging starts: on the way and at the door
  too). Keep posting GPS: the customer sees the van move. Offer the buttons
  in `job.allowed_actions`: `set_off`, `arrived`, `no_show` (enable it from
  `wait_ends_at`), `cannot_charge` (pick a reason), `release`. Send the
  phone's `position` with set-off, arrived and no-show; on `409
  van_location_needed` ask the Driver to turn on location, on `409
  not_at_place` say they are not at the pin yet. At the door and after, show
  `job.charging`: `start` sends a connector from `charging.connectors` and,
  when `code_needed`, the customer's 6-digit code (`409 code_wrong`: ask
  again; `409 code_locked`: wait until `code_locked_until`); `stop` needs a
  reason (OTHER needs a note); `finish` ends the booking between charges
  (DONE, VAN_BATTERY_EMPTY, CHARGER_FAULT); after the close (`job.closed_at`)
  ask for `cable_stowed` before `charging.freed_at`. On
  `driver.charge_before_session` / `driver.charge_after_session` ask for the
  van battery reading. On `driver.booking_assignment` the office changed
  the Driver's booking (moved it to another van or cancelled it): read
  `/api/v1/driver/roaming/current` again; the job is gone. An office request
  arrives as a normal `driver.roaming_offer`. Past jobs: `GET
  /api/v1/driver/roaming/jobs`, 20 a page, newest first (send `before` and
  `before_id` from `next_before` and `next_before_id` for more); show the
  Zone, van, times, `end_reason`, km and `charges` / `energy_wh`. There is no
  money and no customer detail on a past job.
- Driver daily summary and documents: `GET /api/v1/driver/work/summary` is
  the last 7 days, newest first (send `from` and `to` for up to 31 days):
  show hours from `minutes_on_duty`, `jobs`, `charges`, `energy_wh` and the
  `offers` counts. `GET /api/v1/driver/documents` lists what the office
  stored, view only; show `EXPIRING_SOON` with `days_left` and, for
  `EXPIRED`, "Contact your office to renew this". Open a file with
  `GET /api/v1/driver/documents/{document_id}/files/front` or `/back` (only
  when `back` is not null) and the bearer token; do not keep a copy on the
  phone. On `503 driver_documents_unavailable` say the file cannot be opened
  right now.
- Customer disputes: on a charge, van booking or wallet row, offer "Report a
  problem": `POST /api/v1/app/support/tickets` with `subject`, `body`,
  `link` `{type: CHARGING_SESSION | ROAMING_BOOKING | WALLET_TRANSACTION, id}`
  and `dispute_reason` (`CHARGED_TWICE`, `WRONG_AMOUNT`, `FAILED_BUT_BILLED`,
  `REFUND_NOT_RECEIVED`, `OTHER`). On 409 `dispute_already_open`, open the
  ticket named by `error.open_ticket_id` instead. Tickets show `kind` and,
  for a dispute, `link`; filter with `kind=DISPUTE`. Staff screens (CPO
  portal) get the same fields on the existing customer ticket routes.
- Customer inbox: `GET /api/v1/app/inbox` lists saved messages, 20 a page,
  newest first (send `before` and `before_id` from `next_before` and
  `next_before_id` for more), each with `title`, `body`, `type`,
  `resource_type` / `resource_id` (open the booking or support ticket),
  `created_at` and `read_at` (null while unread). Show `unread_count` as the
  badge. `POST /api/v1/app/inbox/{message_id}/read` when a message is opened,
  `POST /api/v1/app/inbox/read-all` for "mark all read". On the live feed
  event `customer.inbox_message`, refresh the list or badge. Messages cannot
  be deleted.
- Notification settings (customer and Driver app): draw the screen from `GET
  /api/v1/app/notification-settings` or `GET
  /api/v1/driver/notification-settings`; keep no topic names in the app. A
  topic with `can_change: false` is a locked switch with `locked_reason`
  beside it. Change one with `PUT .../notification-settings/{topic}`
  `{"enabled": false}`. On `409 notification_topic_locked` put the switch back
  and show the message. Read the screen again when it opens and on the live
  message `notification.settings_changed`. Pop-ups: show one only for a `push`
  frame; the server leaves the frame out when the topic is off.
- Driver inbox: the same three calls as the customer inbox, under
  `/api/v1/driver/inbox`; live message `driver.inbox_message`.
- Account delete (customer app): `POST /api/v1/app/account/delete`
  `{password}`; `204` = deleted, sign the user out. `403 invalid_password`.
  `409 account_not_deletable` carries `error.reasons`, a list; show one line
  per reason (open charge, open booking, unpaid booking bill, money held,
  money left in the wallet, money owed, top-up in progress, open dispute).
  Login answers `403 customer_blocked` when the operator blocked the account
  (show "account blocked, contact support"). A start or booking can answer
  `403 customer_not_active`. Wallet rows made by the operator carry `kind`
  (`OFFICE_CREDIT` / `OFFICE_CORRECTION`) and `reason_label`; inbox messages
  `customer.wallet_adjusted` (`resource_type` `WALLET_ADJUSTMENT`, open the
  wallet) and `customer.account_unblocked` (`CUSTOMER`).
- A top-up that is paid but not confirmed (customer app): when
  `POST /api/v1/app/wallet/recharge/verify` fails with `409
  payment_not_captured`, `502`, or no answer, say "Your payment is being
  checked. The money will appear in your wallet shortly", never that it
  failed. The backend asks Razorpay by itself and sends the inbox message
  `customer.top_up_arrived` (`resource_type` `WALLET_RECHARGE`, open the
  wallet). Refresh the wallet when the app comes back to the front.
- Driver app: on `driver.booking_charger_offline` show that the van's charger
  lost its connection and that the Driver should check its power and internet.
- Driver app, charger question: when `charger_check` (in
  `GET /api/v1/driver/unit` and in every telemetry answer) is not null, show
  "Is your charger working?" with Yes and No. Send the answer as
  `charger_working` with the position and the battery level in one
  `POST /api/v1/driver/unit/telemetry`. While `needed` is true say that
  customers cannot see the van; remind the Driver shortly before
  `valid_until`. When it is null, do not ask.
- CPO portal, van booking settings: a switch `chargers_can_go_offline` and a
  number `charger_check_minutes` (5 to 30). A save replaces the whole row, so
  always send both back. Van reasons `charger_check_needed` and
  `charger_not_working` are new; `cow.booking_charger_offline` carries
  `reason`.
- A start that ends without a charge (customer app): about 8 to 10 minutes
  after the tap the held money is released, the start shows `REJECTED` (the
  charger refused) or `EXPIRED`, and the inbox message
  `customer.charge_not_started` (`resource_type` `CHARGING_START`,
  `resource_id` the start's id) says why and what to do next. Stop showing
  "starting" and offer a new start.
- CoW Driver app sign-in: there is no signup and no application screen; CPO
  staff create the Driver. First sign-in (and every forgotten password):
  `POST /api/v1/driver/auth/password/forgot` `{email}` (always 202, no
  challenge in the body), then ask for the 6-digit code and the recovery ID
  from the email and send them as `code` and `challenge_id` with
  `new_password` to `POST /api/v1/driver/auth/password/reset`, then the
  normal login. If `DRIVER_PASSWORD_RESET_URL_TEMPLATE` is set, the email
  also links to that page with `challenge_id` in it. A suspended Driver can
  sign in but cannot start duty.
- CoW Driver app, one device at a time: send `log_out_other_devices: false`
  with the code to `POST /api/v1/driver/auth/login/verify`. On `409
  other_device_active` ask "Log out the other device and continue here?" and
  show `other_device.last_active_at`. Continue: send the same `challenge_id`
  and `code` with `true`; if the code has expired meanwhile
  (`401 invalid_challenge`), start the login again. Cancel: nothing to send.
  On `401 logged_in_elsewhere` from any Driver route or from `auth/refresh`,
  delete the stored tokens, do not refresh or retry, and show the login screen
  with "You are logged in on another device". Shift, van and job carry on for
  the device that is logged in.
- CPO portal, new charger: make the QR code from `charger_id`. Show
  `charger_connection_url_ws`/`_wss` and `ocpp_identity` as private, for the
  installer only; they no longer contain the public ID.
- CoW Driver app: on duty, post a GPS position to
  `POST /api/v1/driver/unit/telemetry` at least every 30 minutes and after
  every move, or the van stops being sellable. Set the stand with
  `PUT /api/v1/driver/unit/fixed-spot` (point + label 3 to 80 characters); it
  is refused while charging (`409 unit_busy`). When `fixed_spot.set_by` is
  OFFICE, show "set by office" and hide edit and clear
  (`409 spot_set_by_office`).
- CoW Driver app mode switch: show a FIXED/ROAMING switch from
  `GET /api/v1/driver/unit` `mode_switch`. Hide it when `allowed_by_office`
  is false ("the office manages your mode"); disable it with the
  `blocked_reason` text when `can_switch_now` is false (off duty, van not
  active or not in a Zone, charging in progress). Switch with
  `PUT /api/v1/driver/unit/operating-mode` `{"operating_mode": "ROAMING"}`;
  it answers the same body as `GET /driver/unit`, and resending the current
  mode is harmless. Still handle every `409` (`zone_mode_not_ready`: the Zone
  cannot sell that mode yet). Leaving FIXED ends the FIXED spot.
- CoW Driver app live messages: while signed in, keep one
  `GET /api/v1/driver/realtime/stream` open (fetch streaming with the same
  two headers; reconnect with `Last-Event-ID`). Frames are the Driver's own
  messages (`driver.duty_ended`, `driver.unit_changed`, the 30-minute
  `driver.charge_reminder` and `driver.location_reminder`, ...). A frame named
  `push` with the same id carries a `title` and `body`: show it as a local
  notification. On connect and after any message, reload `GET /driver/work`
  and `GET /driver/unit`; the stream is a hint, REST is the truth. A new
  connection without `Last-Event-ID` does not replay old messages.
- CoW (CPO portal) live messages: the existing staff stream
  `GET /api/v1/cpo/operations/realtime/stream` also carries the `driver.*`
  and `cow.*` records (Driver shift started or ended, van charge or location
  30 minutes old, ...); `data.driver_id` names the Driver. Ignore types you
  do not show.
- CoW (CPO portal) Driver onboarding: there is no application queue or
  review screen any more. "Add Driver" posts `POST /api/v1/cpo/cow/drivers`
  `{email, full_name, phone?, active?, inactive_reason?, profile?}` and gets
  `201` with the Driver detail; `active: false` creates it SUSPENDED (switch
  it on later with `/reinstate`). Handle `409 driver_already_registered`.
  Tell staff the Driver signs in first with "forgot password" in the Driver
  app. Edit details with `PUT /drivers/{driver_id}/details`, sending
  `expected_profile_version` = `profile.version` (0 while `profile` is null)
  and the whole form (missing fields are cleared); on
  `409 driver_profile_version_conflict` reload and let the user redo it.
  Documents: `GET /drivers/{driver_id}/documents` lists them;
  `POST` the same path as multipart (`label` and `front` required, `back`,
  `doc_type` preset, `number`, `aadhaar_last4`, `expiry_date` optional; files
  JPEG, PNG or PDF up to 5 MiB) answers `201`; `DELETE
  /drivers/{driver_id}/documents/{document_id}` answers `204`; download a side
  from `.../files/front` or `.../files/back` with the staff bearer (fetch it,
  then show or save the blob; it is sent as an attachment). Hide upload when
  the server answers `503 driver_documents_unavailable`, and stop at
  `max_documents` (`409 driver_document_limit`). Never ask for or show a full
  Aadhaar number: only `aadhaar_last4`.
- CoW (CPO portal) actors: on a Unit, `updated_by_user_id` is null when the
  Driver changed the mode (`updated_by_driver_id` is set instead); on Unit
  history, `changed_by_user_id` is null on `MODE_CHANGED` rows
  (`changed_by_driver_id` is set). Show the Driver's name there, never look up
  a null user id. The Driver roster and Driver detail carry
  `mode_switch_allowed` (the per-Driver toggle, default true).
- CoW (CPO portal): Unit edit, Zone/mode assign, Zone unassign, MAINTENANCE
  and retire answer `409 unit_busy` while the Unit's charger has an unfinished
  session. The Unit view says so: `busy: true`, and `allowed_actions` keeps
  only SET_ACTIVE (MAINTENANCE Units). Show a "charging in progress" state and
  hide the other actions. It is a snapshot, so still handle `409 unit_busy`:
  show the message, keep the form, and let the user retry once the session has
  finished.
- CoW (CPO portal) ROAMING office routes: manage van bookings under
  `/api/v1/cpo/cow/roaming/*` (board, detail, van choices, assign, reassign,
  cancel, problems, driver offer counts) and ROAMING settings under
  `/api/v1/cpo/cow/roaming-settings`, `/api/v1/cpo/cow/zones/{zone_id}/roaming-settings`,
  and `/api/v1/cpo/cow/roaming-settings/{settings_id}/versions`. Never expect
  customer email or the 6-digit booking code in office views; stop an active
  van charge via `POST /api/v1/cpo/charging-sessions/{session_id}/close`.
  CPO wallet transaction lists now include optional `roaming_booking_id` and
  `site` (`HUB`, `COW_FIXED`, or `COW_ROAMING`) for charge and booking rows.

## 8. SuperAdmin specifics

- CPO slug preflight is advisory: `available=true` does not reserve it, so the
  final create must still handle `409 cpo_slug_conflict`.
- CPO create and profile forms send a complete snapshot; GSTIN and every
  address field are required (see ADR 0015 for GSTIN rules). Reasons are
  trimmed, 3–500 characters.
- Creating a CPO with a new admin email puts the temporary password only in the
  encrypted welcome job; the welcome job is rejected before the CPO transaction
  commits if that credential is absent. `201` proves the mail job committed,
  not that it was delivered: show the primary-admin mail status
  (`PENDING`/`PROCESSING`/`FAILED`/`SENT`). `503 mail_unavailable` means nothing
  was created.
- Suspension revokes CPO staff sessions; app-ID rotation affects CPO clients
  immediately; CPO session revocation does not touch customer or platform
  sessions. Say so in confirmations.
- Subscription status never grants or removes CPO access. There is no platform
  billing, checkout, invoice or webhook UI. Workers are observable only.
- Treat audit `action`/`entity` strings and event `data`/`details` as untrusted
  JSON: render as text, keep a fallback label for unknown values, and keep
  audit records out of third-party analytics.

## 9. Security checklist

Render server strings as text, never HTML. Redact `Authorization` in error
reporting and network tooling. Avoid third-party analytics on login, OTP,
password, admin and audit screens. Never request or show provider secrets,
OTPs, temporary passwords, refresh tokens or mail bodies. Clear tokens,
challenge state, streams and cached private data on logout or scope mismatch.
Never call the HAL from a browser or app.
