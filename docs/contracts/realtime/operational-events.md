# CMS Operational Events

## Purpose and Authority

Operational events are durable, scope-filtered invalidation hints written in
the same CMS transaction that accepts a newer HAL-derived projection fact.
They never contain HAL credentials, raw provider payloads, OCPP transaction
identifiers, or financial truth. The corresponding REST projection is always
authoritative after reconnect, duplicate delivery, or a missed event.

For `resource_type=CHARGING_SESSION`, `resource_id` is always the materialized
CMS `charging_sessions.id`, not the originating `cms_start_intent_id`. A User
App consumer can therefore refetch it directly through
`GET /api/v1/app/charging-sessions/{resource_id}`. Meter events whose sequence
is no longer the stored committed session sequence are suppressed rather than
emitted as misleading invalidations.

## Scoped Recovery and Streams

| Consumer | REST recovery | SSE stream | Scope |
| --- | --- | --- | --- |
| CPO `chargers.operations` | `GET /api/v1/cpo/operations/events` | `GET /api/v1/cpo/operations/realtime/stream` | Authenticated active CPO membership, matching `X-CPO-App-ID`, and fresh `chargers.operations` |
| CPO `chargers.operations` live-session table | `GET /api/v1/cpo/operations/live-sessions/snapshot` | `GET /api/v1/cpo/operations/live-sessions` | Authenticated active CPO membership, matching app ID, and fresh `chargers.operations`; full initial/replacement `LiveChargingSessionListResponse` snapshots only |
| Platform | `GET /api/v1/platform/cpos/{cpo_id}/operations/events` | `GET /api/v1/platform/cpos/{cpo_id}/operations/realtime/stream` | `PLATFORM`, selected existing CPO, observation only |
| CoW Driver app | Existing `GET /api/v1/driver/work` and `GET /api/v1/driver/unit` | `GET /api/v1/driver/realtime/stream` | Strict Driver session and matching app ID; only records scoped to that Driver whose type is a Driver message type (below); no cursor starts from now |
| User App legacy/general feed | `GET /api/v1/app/operations/events` | `GET /api/v1/app/operations/realtime/stream` | Authenticated CPO-local customer and matching app ID; retained invalidation/cursor compatibility only |
| User App live-session collection | `GET /api/v1/app/operations/live-sessions/snapshot` | `GET /api/v1/app/operations/live-sessions` | Authenticated customer/app scope; full initial/replacement `CustomerLiveChargingSessionListResponse` only |
| User App selected charger | Existing `GET /api/v1/app/chargers/{charger_id}` | `GET /api/v1/app/operations/charger-availability?charger_id={public_id}` | Authenticated customer/app scope and current charger visibility; full initial/replacement `CustomerCharger` only |
| User App charger-card batch | `GET /api/v1/app/operations/charger-chargeability?charger_ids=...` | `GET /api/v1/app/operations/charger-chargeability/stream?charger_ids=...` | Authenticated customer/app scope; 1–100 public IDs, full initial/replacement compact `CustomerChargeabilityResponse` only |

REST accepts `after_id` and optional `limit` (1–500; default 100). SSE accepts
the same cursor or `Last-Event-ID` when the query parameter is absent. Records
are ordered by increasing ID; delivery is at least once, so clients deduplicate
the numeric ID and persist only their most recently handled ID.

SSE is bearer-authenticated. Clients use `fetch()` streaming because native
`EventSource` cannot set the bearer or CPO app-ID headers. Streams poll the
durable table, emit `id`, `event`, and JSON `data` frames, heartbeat at the
configured platform realtime interval, and revalidate the durable session at
each heartbeat. A revoked, expired, scope-changed, or CPO-mismatched session
causes stream closure.

The primary CPO live-session stream deliberately does not expose the durable
event log to the frontend. It establishes the latest committed
`CHARGING_SESSION` event watermark **before** reading the current CMS snapshot,
then sends `event: snapshot`. Later committed `charging.session_changed`,
`charging.meter_changed`, or `charging.telemetry_changed` records cause one
`event: live_sessions` replacement snapshot. A post-watermark commit may cause
a redundant projection refresh; it cannot be skipped between snapshot and
event consumption. The data in both frames is the full
`LiveChargingSessionListResponse`, including removal after completion. A
reconnect always gets a current snapshot; JSON recovery and keyset pagination
use `/api/v1/cpo/operations/live-sessions/snapshot`. The retained
`/live-sessions/events` cursor route is advanced reconciliation tooling, not
required for the normal UI. The deprecated `/live-sessions/realtime/stream`
route is a compatibility alias. Both SSE aliases recheck active CPO session,
matching app ID, and `chargers.operations` on heartbeat and
`X-CPO-App-ID` at each heartbeat.

The dedicated User App streams likewise keep operational events internal:
events only wake a committed CMS re-projection and are never sent as their
browser state. `live-sessions` uses a customer-scoped collection: its snapshot
and replacement frames contain all current owned materialized sessions, and a
customer can validly have more than one. Its wake-up filter includes owned
session facts plus tenant-shared charger/connector facts for the collection's
current resources. `charger-availability` is scoped to one already authorized
public charger ID and includes the complete current `CustomerCharger` object,
including customer-specific chargeability. `charger-chargeability` is the
corresponding one-stream batch projection for card UIs; it accepts only public
IDs, omits no-longer-visible IDs, and replaces the complete requested set on
every semantic change. Because chargeability also depends on wallet, holds,
commercial admission, tariff/GST, mapping, administrative lifecycle, durable
occupancy, and freshness, these charger streams watch the retained CPO
operational wake-up set rather than treating OCPP status as the sole trigger.
Both establish a watermark before their initial snapshot, revalidate on
heartbeat, and periodically reproject so time-derived freshness or
chargeability cannot remain stale when no fact arrives. Fingerprints suppress
replacement frames when the projection is unchanged. Reconnect begins with
current state rather than event replay. The generic User App feed remains
unchanged for compatibility.

`can_charge` consumes the existing committed `liveops` predicates and does not
repair or reinterpret their operational `OFFLINE`, `UNKNOWN`, or `STALE`
semantics. Its reason vocabulary preserves that distinction: `CHARGER_OFFLINE`
means the materialized parent connection says offline, while unknown or stale
live evidence returns the corresponding `*_STATE_UNKNOWN` or `*_STALE` reason.

## Event Shape

```json
{
  "id": 42,
  "cpo_id": "uuid",
  "type": "charging.meter_changed",
  "resource_type": "CHARGING_SESSION",
  "resource_id": "uuid",
  "data": {},
  "occurred_at": "2026-08-12T00:00:00Z"
}
```

`customer_id` is present only on customer-scoped stored records. CPO and
Platform consumers receive every record of the tenant. The User App general
feed is an allow-list: a customer receives only records scoped to itself plus
tenant-wide `charger.live_state_changed` and `connector.live_state_changed`.
Every other tenant-wide record (staff charger operations, CoW Driver records,
any type added later) is never returned to a customer unless it is added to
that allow-list on purpose. A record may also be scoped to one CoW Driver of
the CPO; that scope is stored but not serialized, and a record scoped to a Driver
reaches a customer only if it is also scoped to that customer.

Current event types:

| Type | Resource | Scope |
| --- | --- | --- |
| `charging.session_changed`, `charging.meter_changed`, `charging.telemetry_changed` | `CHARGING_SESSION` | the session's customer |
| `charging.command_changed` | `HAL_COMMAND` | the customer who owns the command (start intent or session); staff-only when no owner is found |
| `charger.live_state_changed` | `CHARGER` | tenant-wide, customer-visible |
| `connector.live_state_changed` | `CONNECTOR` | tenant-wide, customer-visible |
| `charger.operation_changed` | `CHARGER_OPERATION` | tenant-wide, staff-only |
| `driver.duty_ending_soon` | `COW_DRIVER_DUTY_SESSION` | one Driver, 15 minutes before `auto_end_at` (`max_end_at` in data) |
| `driver.charge_reminder`, `driver.location_reminder` | `COW_UNIT` | one Driver: no battery / position reading for 30 minutes while on duty with the Unit (`last_observed_at`, null when none) |
| `cow.unit_reading_stale` | `COW_UNIT` | one Driver, staff-only: the same moment as a reminder (`reading` is `BATTERY` or `POSITION`) |
| `driver.duty_ended` | `COW_DRIVER_DUTY_SESSION` | one Driver; `data.end_reason` is `STAFF`, `SUSPENDED`, `MAX_DURATION`, `COW_UNAVAILABLE` or `ACCOUNT_INACTIVE` (never sent for the Driver's own end) |
| `driver.account_suspended`, `driver.account_reinstated`, `driver.mode_switch_changed` | `COW_DRIVER` | one Driver; suspension carries `shift_ended` and `unit_removed`, the switch `mode_switch_allowed` |
| `driver.unit_assigned`, `driver.unit_unassigned`, `driver.unit_changed`, `driver.fixed_spot_changed` | `COW_UNIT` | the Unit's Driver; staff changes only. `driver.unit_changed` carries `change` (`ZONE_ASSIGNED`, `ZONE_UNASSIGNED`, `STATUS_CHANGED`, `RETIRED`), `status`, `operating_mode`, `zone_id`; the spot message `action` (`SET`, `CLEAR`) and `by` (`OFFICE`) |
| `cow.driver_duty_changed` | `COW_DRIVER_DUTY_SESSION` | one Driver, staff-only: the Driver started or ended a shift (`state`) |
| `cow.driver_unit_mode_changed`, `cow.driver_fixed_spot_changed` | `COW_UNIT` | one Driver, staff-only: the Driver switched the Unit's mode or set or cleared its spot |
| `driver.roaming_offer` | `COW_BOOKING` | one Driver: a van booking request to the Driver's van (`booking_id`, `offer_id`, `unit_id`, `expires_at`) |
| `driver.roaming_offer_withdrawn`, `driver.booking_cancelled` | `COW_BOOKING` | one Driver: the request ended without this Driver (timed out, another van accepted, the customer cancelled), or the customer cancelled the accepted booking (`booking_id`, `offer_id`) |
| `cow.booking_accepted`, `cow.booking_declined`, `cow.booking_driver_cancelled`, `cow.booking_changed` | `COW_BOOKING` | the booking's customer: a Driver accepted; every request ended (declined or timed out); the Driver gave the booking back or left shift; any other change (`booking_id`, `status`, `version`) |
| `cow.booking_van_location` | `COW_BOOKING` | the booking's customer: the accepted van's position after each Driver reading, until arrival (`booking_id`, `latitude`, `longitude`, `observed_at`) |
| `cow.booking_offer_changed`, `cow.booking_abandoned` | `COW_BOOKING` | staff-only: a booking's requests changed; a booking left at the van list for 10 minutes closed (`booking_id`, `status`) |
| `cow.booking_charging_changed` | `COW_BOOKING` | the booking's customer: charging under the booking started, stopped, is waiting for a restart or is back at the door (`booking_id`, `status`, `version`) |
| `driver.booking_closed`, `driver.charge_before_session`, `driver.charge_after_session` | `COW_BOOKING` | one Driver: the booking closed after charging or the van was freed without "cable stowed"; enter the van charge before or after charging (`booking_id`, `offer_id`) |
| `cow.booking_fault_closed`, `cow.van_moved_early` | `COW_BOOKING` | staff-only: a booking closed on the operator's side after charging; the van left the place before "cable stowed" (`booking_id`, `status`) |
| `driver.booking_charger_offline` | `COW_BOOKING` | one Driver: the charger of the Driver's booked van has had no connection for 5 minutes and the van has not arrived; once per loss (`booking_id`, `offer_id`) |
| `cow.booking_charger_offline` | `COW_BOOKING` | staff-only: the same moment (`reason` `NO_CONNECTION`), or the Driver answered that the charger does not work where chargers may go offline (`reason` `DRIVER_SAYS_NOT_WORKING`) (`booking_id`, `status`, `unit_id`, `driver_id`, `charger_id`, `reason`, `offline_since`) |
| `driver.booking_assignment` | `COW_BOOKING` | one Driver: the office moved the Driver's accepted booking to another van or cancelled it (`booking_id`, `offer_id`) |
| `cow.booking_office_cancelled` | `COW_BOOKING` | the booking's customer: the operator cancelled the booking (`booking_id`, `status`, `version`) |
| `customer.inbox_message` | `CUSTOMER_INBOX_MESSAGE` | the message's customer: a new inbox message was saved (`message_type`); read `GET /api/v1/app/inbox` for the text and `unread_count` |
| `driver.inbox_message` | `DRIVER_INBOX_MESSAGE` | one Driver: a new saved message (`message_type`); read `GET /api/v1/driver/inbox` |
| `notification.settings_changed` | `NOTIFICATION_SETTINGS` | tenant-wide, reaches customers and Drivers too: the CPO changed what may be switched off, no text; read the notification settings again |
| `customer.charge_finished` | `CHARGING_SESSION` | the customer: the charge ended as someone meant it to (`session_id`). Also saved to the inbox |
| `customer.charge_stopped` | `CHARGING_SESSION` | the customer: the charge ended although they did not end it (`session_id`). Also saved to the inbox |
| `customer.low_balance` | `WALLET` | the customer: a debit took the wallet below 100; not repeated until it was above again. No amount. Also saved to the inbox |
| `customer.news` | `CUSTOMER_NEWS` | the customer: a message the CPO wrote (`title`, `line`). Also saved to the inbox |
| `office.message` | `OFFICE_MESSAGE` | tenant-wide, staff-only: the office's bell list has a new or solved message (`topic`), no text; read the list |
| `customer.wallet_adjusted` | `WALLET_ADJUSTMENT` | the wallet's customer: the operator's office added money or corrected the balance (`wallet_adjustment_id`, `wallet_transaction_id`, `kind`, `direction`, `reason_label`); no amount and no staff note: read the wallet for the money. Also saved to the inbox |
| `customer.top_up_arrived` | `WALLET_RECHARGE` | the customer: a top-up the app never confirmed was found paid and is now in the wallet (`recharge_order_id`, `wallet_transaction_id`); no amount: read the wallet. Not sent when the app confirmed the payment itself. Also saved to the inbox |
| `customer.account_unblocked` | `CUSTOMER` | the customer: the operator unblocked the account. Also saved to the inbox |
| `customer.charge_not_started` | `CHARGING_START` | the customer: a start they asked for ended without a charge and its held money is free (`start_intent_id`, `charger_id`, `connector_id`, `reason`: `start_refused`, `start_accepted_not_begun`, `start_no_answer`, `start_not_sent` or `confirmed_absent`). Also saved to the inbox. Not sent for a start under a van booking |
| `customer.extra_charged` | `CHARGING_SESSION` | the customer: more was taken for a billed charge, because the charger sent its final reading late (`session_id`, `wallet_transaction_id`); no amount: read the session's `debit_notes`, there within about a minute. Also saved to the inbox |
| `cow.booking_extra_charged` | `COW_BOOKING` | the booking's customer: the same for a van booking (`booking_id`, `status`, `version`); read `bill.debit_notes`. Also saved to the inbox |

On the Driver stream, a Driver message meant as a push message
(`driver.duty_ended`, `driver.duty_ending_soon`, `driver.account_*`,
`driver.unit_assigned`, `driver.unit_unassigned`, `driver.unit_changed`,
`driver.charge_reminder`, `driver.location_reminder`, `driver.roaming_offer`,
`driver.roaming_offer_withdrawn`, `driver.booking_cancelled`,
`driver.booking_assignment`, `driver.booking_charger_offline`,
`driver.charge_before_session`,
`driver.charge_after_session`) is followed by a
second frame `event: push` with the same `id`; its data is
`{event_id, type, title, body, resource_type, resource_id, data}` with a
short English title and line. Nothing extra is stored: replay from
`Last-Event-ID` repeats both frames. The User App general feed does the same
for `cow.booking_accepted`, `cow.booking_declined`,
`cow.booking_driver_cancelled`, `cow.booking_charging_changed`,
`cow.booking_office_cancelled`, `customer.wallet_adjusted`,
`customer.top_up_arrived`,
`customer.account_unblocked`, `customer.charge_not_started`,
`customer.extra_charged`, `cow.booking_extra_charged`,
`customer.charge_finished`, `customer.charge_stopped`, `customer.low_balance`
and `customer.news`. A person who switched a topic off gets no `push` frame
for it; the record itself still comes. Office streams never carry `push` frames.

Every Driver-scoped CoW record's `data` carries `driver_id` (and `unit_id`
for Unit records), because the Driver scope itself is not serialized.
Except for `customer.news`, records never carry text typed by staff or Drivers
(reasons, notes); none carries money,
addresses, phone numbers or the customer's booking code; the only position is
the accepted van's, sent to that booking's customer. The REST resources stay
the truth. They are written in the same
transaction as the change they describe.

`charging.telemetry_changed` is
emitted only after a newer accepted `transaction.soc` projection and uses the
same materialized-session resource identity and REST recovery path, so a
SoC-only update invalidates the live detail without depending on
`meter_sequence`.

## Producer, Deduplication, and Recovery

The shared HAL fact ingestor validates the service bearer, schema version,
canonical digest, and `fact_id` before calling the CMS projection socket. A
fact receipt and projection change share one transaction. Exact fact replay is
a no-op; stale connection, connector, and meter sequences do not create an
operational event. A stream is not a command channel and does not invoke HAL.

On reconnect or a gap, read the scoped REST event page, deduplicate records,
then refresh `GET` fleet/charger/session resources. Event retention uses
`PLATFORM_EVENT_RETENTION`; expiry is expected and never makes a client state
authoritative.
