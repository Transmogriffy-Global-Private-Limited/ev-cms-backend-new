# CMS Schema

## CoW module grant, addresses and vehicle compatibility (migrations 000080 to 000082)

- `000080`: `cpo_module_entitlements` stores the CPO-scoped `cow` enabled state, optimistic version, reason/actor/timestamp. Absent row means disabled/version 0. `cpo_module_entitlement_events` preserves real transitions by (CPO,module,version); Platform audit is transactionally coupled. Rollback refuses deletion of recorded grant history.
- `000081`: `cow_customer_addresses` has composite (CPO,customer) ownership FK, bounded location/instruction fields, optional paired coordinates, `is_active`, `is_default`, positive version, and timestamps. A partial unique index `uq_cow_customer_addresses_active_default` permits **at most one** active default per CPO/customer; serialized customer-row locking supports default promotion on removal. Delete is soft. DOWN refuses destructive loss of saved addresses.
- `000082`: the existing `vehicles` table and five customer routes are extended additively with nullable customer-declared EV charging metadata and a positive `version`; saved and temporary CoW vehicle snapshots copy declarations independently. No fabricated charger compatibility, new customer vehicle registry, ServiceJob, HAL action or new HTTP operation. Existing customer/CPO tenant authority preserved.
- The existing `vehicles` table and customer credential system remain authoritative. `BuildCowServiceContext` validates and copies saved/temporary vehicle/address inputs into an internal response; it does not persist jobs or modify saved master data. Details: [grant](contracts/api/cow-module-entitlement.md), [address](contracts/api/cow-customer-service-addresses.md).

## Customer-to-CPO support (migrations 72, 73, and 74)

Migration `000072_customer_cpo_support` extends the existing durable support
tables with `CPO_PLATFORM` and `CUSTOMER_CPO` channel authority. Existing rows
remain CPO_PLATFORM. CUSTOMER_CPO tickets have a required same-CPO `customer_id`
and no administrative creator; CUSTOMER messages/events carry a real customer
foreign key while CPO/PLATFORM actors retain real administrative user identity.
CHECK constraints reject mixed actor scopes and identities. Its down migration
refuses while CUSTOMER_CPO history exists rather than deleting it.

Migration `000073_harden_customer_cpo_support_actor_ownership` adds a unique
`(id, customer_id)` ticket key and replaces the weak customer-only message/event
foreign keys with `(ticket_id, customer_id)` foreign keys to `support_tickets`.
Therefore a CUSTOMER actor must be the exact owner of its ticket, not merely an
existing customer. It preflights mismatched historical actors and fails rather
than rewriting or deleting history; its down migration only restores the prior
weaker foreign-key shape and preserves every row.

Migration `000074_harden_customer_support_owner_immutability` preserves that
exact-owner relationship while making its historical meaning immutable. It
recreates the message/event composite foreign keys with `ON UPDATE RESTRICT`
and the existing `ON DELETE CASCADE`: a ticket-owner update fails if CUSTOMER
history refers to the current owner, instead of cascading a new owner into
historical actor IDs. Its schema-only down migration restores migration 73's
`ON UPDATE CASCADE ON DELETE CASCADE` behavior without changing rows.

## Charger-operation dispatch (migration 70)

Migration `000070_durable_charger_operation_dispatch` freezes mapping identity and connector number, adds fenced claim/attempt/recovery scheduling fields, and conservatively reclassifies legacy PERSISTED rows. See [the transition and migration contract](integrations/charger-operation-recovery.md).

## Customer ratings and charger serial identity (migration 71)

Migration `000071_customer_ratings` adds CPO-scoped customer feedback persistence
and a partial unique index for non-empty charger serial numbers within a CPO.
Composite foreign keys ensure each rating's customer, charger, optional hub,
and optional session belong to its declared CPO. Ratings are 1–5; at most one
rating per customer/session/CPO is allowed. The CPO admin read endpoint is
`GET /api/v1/cpo/customer-ratings`, gated by `customers.read`. Customer
session-owned ratings use `GET`/`PUT /api/v1/app/charging-sessions/{session_id}/rating`;
the API requires a non-null session identity and derives tenant/customer/charger/
hub fields from durable CMS rows while retaining the historical nullable shape.
The customer-visible charger aggregate is not stored: it is a read projection
grouped by `(cpo_id, charger_id)` over rows whose `session_id IS NOT NULL`,
using mandatory `overall_rating` only. The existing
`idx_customer_ratings_charger (cpo_id, charger_id)` supports that bounded
per-page lookup, so no aggregate table, counter, trigger, worker, or migration
is required. `charging_sessions` has no durable hub snapshot; first rating
creation records the owned session charger's then-current `hub_id`, and later
rating replacements preserve that frozen rating context.

## Purpose

The initial migration preserves every business area from the supplied CMS
schema while correcting the ownership model so CPO data is tenant-scoped.

Migration files:

- `db/migrations/000001_cms_schema.up.sql`
- `db/migrations/000001_cms_schema.down.sql`
- `db/migrations/000002_auth_credentials.up.sql`
- `db/migrations/000002_auth_credentials.down.sql`
- `db/migrations/000003_cpo_provisioning.up.sql`
- `db/migrations/000003_cpo_provisioning.down.sql`
- `db/migrations/000004_customer_signup.up.sql`
- `db/migrations/000004_customer_signup.down.sql`
- `db/migrations/000005_customer_authentication.up.sql`
- `db/migrations/000005_customer_authentication.down.sql`
- `db/migrations/000006_platform_operations.up.sql`
- `db/migrations/000006_platform_operations.down.sql`
- `db/migrations/000007_subscriptions.up.sql`
- `db/migrations/000007_subscriptions.down.sql`
- `db/migrations/000008_platform_billing.up.sql`
- `db/migrations/000008_platform_billing.down.sql`
- `db/migrations/000009_retire_subscriptions_and_platform_billing.up.sql`
- `db/migrations/000009_retire_subscriptions_and_platform_billing.down.sql`
- `db/migrations/000010_cpo_superadmin_dependency.up.sql`
- `db/migrations/000010_cpo_superadmin_dependency.down.sql`
- `db/migrations/000011_cpo_required_registration_fields.up.sql`
- `db/migrations/000011_cpo_required_registration_fields.down.sql`
- `db/migrations/000012_restore_manual_subscriptions.up.sql`
- `db/migrations/000012_restore_manual_subscriptions.down.sql`
- `db/migrations/000013_retire_dormant_subscription_entitlements.up.sql`
- `db/migrations/000013_retire_dormant_subscription_entitlements.down.sql`
- `db/migrations/000014_complete_superadmin_surface.up.sql`
- `db/migrations/000014_complete_superadmin_surface.down.sql`
- `db/migrations/000015_tariff_effective_dates.up.sql`
- `db/migrations/000015_tariff_effective_dates.down.sql`
- `db/migrations/000028_cms_hal_charging_vertical.up.sql`
- `db/migrations/000028_cms_hal_charging_vertical.down.sql`
- `db/migrations/000029_add_tariff_fields.up.sql`
- `db/migrations/000029_add_tariff_fields.down.sql`
- `db/migrations/000030_add_settings_table.up.sql`
- `db/migrations/000030_add_settings_table.down.sql`
- `db/migrations/000031_add_state_to_gsts.up.sql`
- `db/migrations/000031_add_state_to_gsts.down.sql`
- `db/migrations/000032_add_state_to_hubs.up.sql`
- `db/migrations/000032_add_state_to_hubs.down.sql`
- `db/migrations/000033_operational_realtime_events.up.sql`
- `db/migrations/000033_operational_realtime_events.down.sql`
- `db/migrations/000034_add_assigned_to_to_tariffs.up.sql`
- `db/migrations/000034_add_assigned_to_to_tariffs.down.sql`
- `db/migrations/000035_add_gst_id_to_hubs.up.sql`
- `db/migrations/000035_add_gst_id_to_hubs.down.sql`
- `db/migrations/000036_add_customer_visibility_to_chargers.up.sql`
- `db/migrations/000036_add_customer_visibility_to_chargers.down.sql`
- `db/migrations/000037_correct_tariff_targeting.up.sql`
- `db/migrations/000037_correct_tariff_targeting.down.sql`
- `db/migrations/000038_separate_tariff_gst_and_require_charger_hub.up.sql`
- `db/migrations/000038_separate_tariff_gst_and_require_charger_hub.down.sql`
- `db/migrations/000039_make_worker_current_instance_explicit.up.sql`
- `db/migrations/000039_make_worker_current_instance_explicit.down.sql`
- `db/migrations/000040_rename_tariff_price_per_unit.up.sql`
- `db/migrations/000040_rename_tariff_price_per_unit.down.sql`
- `db/migrations/000041_add_wallet_balance_to_settings.up.sql`
- `db/migrations/000041_add_wallet_balance_to_settings.down.sql`
- `db/migrations/000042_correct_tariff_energy_unit_to_kwh.up.sql`
- `db/migrations/000042_correct_tariff_energy_unit_to_kwh.down.sql`
- `db/migrations/000043_backfill_default_cpo_settings.up.sql`
- `db/migrations/000043_backfill_default_cpo_settings.down.sql`
- `db/migrations/000044_temporal_tariff_fallback.up.sql`
- `db/migrations/000044_temporal_tariff_fallback.down.sql`
- `db/migrations/000045_charging_session_occupancy_and_reconciliation.up.sql`
- `db/migrations/000045_charging_session_occupancy_and_reconciliation.down.sql`
- `db/migrations/000046_auth_challenge_and_readiness_invariants.up.sql`
- `db/migrations/000046_auth_challenge_and_readiness_invariants.down.sql`

## Supplied Model Mapping

| Supplied concept | Implemented data |
|---|---|
| `Role` | `platform_admins` for superadmin authority and the fixed `role` on `cpo_memberships` for CPO staff |
| `User` | `users` |
| `UserSetting` | `user_settings` |
| `CPOProfile` | `cpos`; the CPO is now an organization/tenant rather than a one-to-one user profile |
| `UserGroup` | tenant-owned `user_groups` |
| App user | `customers`, a credential-owning account local to one CPO |
| `Hub` | tenant-owned `hubs`, including non-negative sanctioned load in kW (`0` when not recorded) |
| `Charger` | tenant-owned `chargers`, with optional same-CPO hub assignment and a `customer_visibility` publication gate; a new row gets a public `charger_id` and a different, private `ocpp_identity` |
| `Connector` | tenant-owned `connectors` |
| Group-to-hub access | `user_group_hubs` |
| Group-to-charger access | `user_group_chargers` |
| Favorite hubs | `customer_favorite_hubs` |
| Favorite chargers | `customer_favorite_chargers` |
| `GST` | tenant-owned `gsts` |
| `Tariff` | tenant-owned `tariffs` |
| `Wallet` | one tenant-owned `wallet` per customer |
| `WalletTransaction` | `wallet_transactions` |
| `ChargingSession` | `charging_sessions` |
| `Payment` | `payments` |
| `AuditLog` | `audit_logs`; `cpo_id` is nullable for platform events |
| CMS HAL charging consumer | `charging_start_intents`, `wallet_holds`, `hal_command_records`, `hal_fact_receipts`, `hal_charger_mappings`, `hal_charger_runtime`, `hal_connector_runtime`, and scheduler-only `charging_reconciliation_cursors` |
| Charger status history (uptime) | `charger_connection_history` (one row per real change of a charger's online, offline or unknown state) and `connector_status_history` (one row per real change of a connector's OCPP status); written by the HAL fact projection in the transaction that advances `hal_charger_runtime` / `hal_connector_runtime`; a repeat of the same status is not stored, except a connection that took over from one still open (`replaced_open_connection`); rows go with their charger or connector on delete |
| Disputes | `support_tickets.dispute_reason` plus one of `charging_session_id`, `roaming_booking_id`, `wallet_transaction_id` on a customer ticket; session and booking keys include `(cpo_id, customer_id)`, so only the customer's own item fits; one open (`OPEN`/`IN_PROGRESS`) dispute per item by partial unique index |
| Office wallet actions | `wallet_adjustments` (one office credit or correction: action, direction, amount, reason category, staff note, optional dispute, staff member); 1:1 with its `wallet_transactions` row, which links back through `wallet_adjustment_id` |
| Notification settings | `notification_topic_rules` (what a CPO lets people switch off), `customer_notification_choices`, `driver_notification_choices` (each person's switches), `staff_notification_choices` (each staff member's Email and Pop-up boxes); no row means the default |
| Driver inbox | `driver_inbox_messages`, same shape as the customer inbox |
| Messages to customers | `customer_news` and `customer_news_groups` (title, line, all customers or groups, send time, status, how far sending got) |
| Office notifications | `office_messages` (bell list), `office_message_reads`, `office_problems` (what the checker has seen), `office_checks` (one row per CPO: first look, last daily summary) |
| CPO mailbox | `cpo_mailboxes` (own SMTP mailbox; password sealed with the credential key) |
| Browser pop-ups | `web_push_keys` (one key pair, private key sealed with the credential key), `staff_push_subscriptions` (one row per browser) |
| Customer inbox | `customer_inbox_messages` (one saved message for one customer: type, fixed title and line, optional resource, `read_at`); tenant-composite key to the customer, removed with the customer; kept with no delete |
| Durable operational notification | `operational_events`, scoped to a CPO and optionally a customer or a CoW Driver |

## Important Data Corrections

- Tenant-owned tables carry `cpo_id`.
- Composite foreign keys prevent a CPO from relating its customer, group, hub,
  charger, connector, tariff, wallet, session, or payment to another CPO's row.
- Financial values use PostgreSQL `numeric` and Go exact decimals rather than
  floating point.
- Sessions retain the HAL-issued integer `transaction_id`, integer meter Wh,
  billing totals, tariff/tax snapshots, timestamps, status, and stop reason.
- The CMS charger UUID is separate from the six-character public charger ID.
  New charger creation generates a second, private six-character
  `ocpp_identity` for the charger's connection; neither ID is in use as either
  ID of another charger. Older rows retain their stored identity, which can
  equal the public ID.
- A charger can be created without a hub. When assigned, its nullable composite
  `(cpo_id, hub_id)` foreign key ensures the hub belongs to the same CPO.
- Connector number is unique per charger.
- Historical and financial records use restrictive deletion rules rather than
  destructive cascades.
- Migration twenty-eight extends the legacy session projection with exact HAL
  transaction correlation and live meter fields. It adds durable CMS business
  intent/hold/receipt/projection tables; the HAL database remains separate.
- Migration forty-five corrects connector ownership: only an unmaterialized
  open start intent reserves before session materialization, then at most one
  `ACTIVE`, `STOP_PENDING`, or `RECONCILIATION_REQUIRED` session reserves the
  connector. It extends the session CHECK constraint for reconciliation and
  refuses migration if existing rows violate either occupancy invariant.
- Migration sixty-seven adds `charging_reconciliation_cursors` and a partial
  open-session UUID index solely for fair bounded HAL completion polling. The
  cursor is not charging, financial, or occupancy truth and does not change
  `charging_sessions.updated_at` to schedule work.
- Migration sixty-nine adds nullable `charging_sessions.settled_at`. Existing
  settled rows retain `NULL` because migration time is not their historical
  financial-finality time; new CMS settlement transitions persist the fact.
  It also adds the downstream-only `charging_session_invoices` aggregate,
  content-addressed immutable `invoice_assets` plus per-invoice references,
  CPO/Indian-financial-year serial allocation, the one-row email-rollout
  control, and independent invoice-delivery state. The invoice tables do not
  participate in charging, wallet, payment, or HAL mutation.
- Migration twenty-nine adds `tariff_type`, `price_type`, and `units` columns.
  Migration forty renames the durable tariff amount from `price_per_kwh` to
  `price_per_unit` without recreating values or inventing missing metadata.
  Migration forty-two renames the `watt/hour` enum value to `kwh` without
  changing those exact numeric values: energy prices are commercial per-kWh
  values while OCPP meter readings remain integer Wh. New CPO writes must use
  a supported fixed combination: energy/kWh, time/minutes, or per-session with
  no unit. Incomplete legacy live tariffs
  remain durable records but are not eligible for new customer pricing or
  charging until corrected deliberately.
- Migration thirty adds the tenant-owned `settings` table with one unique row
  per CPO, optional invoice logo path, and optional invoice note. It references
  `cpos(id)` and uses the existing `gen_random_uuid()` database function.
- Migration forty-one adds non-negative, zero-default integer wallet minimum
  and buffer columns. Migration forty-three inserts the missing blank settings
  row for every existing CPO without touching an existing row; application CPO
  provisioning creates the same zero-default row in its transaction. A new
  charging start locks the settings with the CPO and wallet, requires the
  configured minimum, and uses the post-buffer balance for its hold and HAL Wh
  limit.
- Migration thirty-one added nullable GST state and made legacy GST-rate
  columns nullable. Migration forty-six refuses to proceed while any GST state
  is unknown, then makes `gsts.state` non-null to match the current API/domain
  requirement; nullable rate components remain historical state.
- Migration forty-six adds partial current-challenge uniqueness for
  administrative `(user_id, purpose)`, customer `(cpo_id, customer_id, purpose)`,
  and signup `(cpo_id, normalized email)` identities. It diagnoses duplicate
  current rows instead of selecting a winner or deleting history.
- `wallet_recharge_payments.payment_method` remains nullable: provider payloads
  may omit the method, and the Go model represents that absence as `nil` rather
  than an invented empty string. `connectors.connector_max_capacity` remains a
  verified historical, unused schema residue and is intentionally not removed
  in this safety-focused migration.
- Migration thirty-two adds the required hub `state` persistence column with a
  compatibility default for existing records; the API enforces non-empty state
  values for new and updated hubs.
- Migration thirty-three adds the durable `operational_events` ledger. Its
  CPO/customer foreign keys preserve tenant ownership, and cursor/retention
  indexes support scoped REST replay and SSE recovery without making realtime
  delivery the source of truth.
- Migration thirty-four added `tariffs.assigned_to` using the PostgreSQL
  `tariff_assignment_type` enum. Migration thirty-seven normalizes legacy
  composite scope rows with `usergroup > charger > hub` precedence, makes
  `assigned_to` non-null, makes all three target IDs nullable, and enforces one
  target plus a matching assignment. The charger target foreign key is
  `(cpo_id, charger_id)` to allow independent same-CPO chargers without
  inventing hub context. Its guarded rollback refuses non-hub targets rather
  than deleting data or fabricating a hub relationship.
- Migration thirty-five adds nullable `hubs.gst_id` with a same-CPO foreign key
  to `gsts`. The CPO hub GST assignment APIs own assign, read, replace, and
  unassign behavior; no cross-CPO GST can be attached. Migration forty-two
  additionally makes a non-null `(cpo_id, gst_id)` unique so one profile has at
  most one Hub assignment; application transactions serialize Hub/GST relation
  changes and validate the resulting state/rate relationship.
- Migration thirty-eight makes tariffs commercial-only by dropping the legacy
  `tariffs.gst_id` only when every legacy association is null. It also makes a
  hub mandatory for active or customer-visible chargers, normalizing existing
  hubless rows to hidden and inactive before adding database checks.
- `HALChargerRuntime` and `HALConnectorRuntime` explicitly map through GORM
  `TableName` methods to the singular `hal_charger_runtime` and
  `hal_connector_runtime` tables created by migration twenty-eight.
- Migration `000107` adds the two status history tables. Each row is unique
  per charger (or connector) and HAL sequence, so a replayed fact stores
  nothing twice; foreign keys are tenant-composite and cascade on charger or
  connector delete. The down migration refuses once any history exists,
  because history cannot be rebuilt.
- Migration `000108` adds `customer_inbox_messages`, keyed
  `(cpo_id, customer_id)` to `customers`, with a page index and a partial
  unread index. The down migration refuses once any message exists.
- Migration `000109` adds the dispute columns to `support_tickets`: a reason
  CHECK, a CHECK that a reason comes with exactly one link (customer tickets
  only) and none without, composite foreign keys to `charging_sessions` and
  `cow_roaming_bookings` `(cpo_id, customer_id, id)` and to
  `wallet_transactions` `(cpo_id, id)` (the wallet owner is checked by the
  service), and three partial unique indexes for one open dispute per item.
  The down migration refuses once any dispute exists.
- Migration `000110` lets `customers.status` be `DELETED` (with `deleted_at`,
  CHECK that the two go together) and adds the block fields
  `blocked_reason`, `blocked_at`, `blocked_by_user_id` (only on a BLOCKED
  row); adds `wallet_adjustments` (tenant-composite keys to the wallet, its
  wallet row and the customer's own support ticket; a CREDIT_OFFICE is always
  a CREDIT; note 5-500 characters) and `wallet_transactions.wallet_adjustment_id`
  (a row with it has no session, booking or top-up link); and adds
  `CUSTOMER_ACCOUNT_DELETED` to the `mail_outbox` template CHECK (`NOT VALID`).
  The down migration refuses once a deleted customer, an office wallet action
  or an account-deleted mail exists.
- Migration `000111` is the CPO analytics base: indexes on
  `(cpo_id, date)` for sessions (`settled_at`, `start_time`), starts, wallet
  transactions, bookings (`created_at`, `billed_at`) and both invoice tables;
  and one starting row in `charger_connection_history` and
  `connector_status_history`, dated when `000107` was applied, for each
  charger and connector that has not changed since. The down migration drops
  the indexes and keeps the rows.
- Migration `000112` adds to `charging_sessions` the last believable meter
  reading (`believable_meter_wh`, `believable_meter_at`), what the charger
  reported when a bill was limited to a safe reading
  (`reported_meter_stop_wh`, `reported_end_time`, `bill_limited_reason`
  `IMPOSSIBLE_READING`, `bill_limited_at`) and a remembered staff close
  (`close_requested_at`, `close_requested_by`, `close_request_reason`,
  `close_request_dropped_at`), with CHECKs that each group goes together and
  partial indexes for the limited bills and the open requests. Running
  charges start from their latest reading. The down migration refuses once a
  bill was limited.
- Migration `000113` adds GST debit notes: `debit_notes` (one per late wallet
  debit, unique `wallet_transaction_id`; exactly one of `session_invoice_id`
  and `booking_invoice_id`; number `DN/<year>/<serial>`, taxable + gst =
  total; immutable `snapshot`; the same generation states and READY checks as
  invoices), `debit_note_deliveries` (one email per note, same states as
  `invoice_deliveries`) and `debit_note_number_sequences` (own series per CPO
  and financial year; `invoice_number_sequences` is untouched). The down
  migration refuses once a note was issued.
- Migration `000114` links office money to its bill and adds GST credit notes:
  `wallet_adjustments` gains `charging_session_id` or `roaming_booking_id`
  (same customer; only for `CHARGE_REFUND` and `BILLING_MISTAKE`; NULL on
  older rows) and `gst_paper` (`CREDIT_NOTE`, `DEBIT_NOTE`, `TOO_LATE`).
  `credit_notes`, `credit_note_deliveries` and `credit_note_number_sequences`
  are the debit note tables for money given back, numbered
  `CN/<year>/<serial>`. The down migration refuses once a refund named a bill
  or a credit note was issued.
- Migration `000115` adds one index, `ix_audit_logs_cpo_activity` on
  `audit_logs (cpo_id, created_at DESC, id DESC) WHERE user_id IS NOT NULL`,
  for the CPO activity log. No table or data changes. From this release price
  changes keep `details.previous_fields` beside `changed_fields`.
- Migration `000116` adds the top-up re-check to `wallet_recharge_orders`:
  `next_check_at` (when Razorpay is asked next; NULL when there is nothing left
  to ask; read only for `PAYMENT_PENDING` orders; partial index),
  `check_count`, and `office_reason` (`REFUNDED`, `PARTLY_REFUNDED`,
  `AMOUNT_MISMATCH`, `ACCOUNT_DELETED`, `OFFICE_CREDITED`, `NOT_CHECKED`): why
  received money was not added by itself. Every unfinished top-up from before
  gets a check; one older than 7 days is asked about once.
  `cow_roaming_booking_vans.charger_offline_told_since` is the loss of
  connection (or the Driver's "does not work") already told.
  `cow_roaming_settings` gains `chargers_can_go_offline` and
  `charger_check_minutes` (5 to 30), `cow_unit_telemetry` gains
  `charger_working` (only on a Driver's reading with a position and a battery
  level; partial index `ix_cow_unit_telemetry_unit_charger_answer`). The down
  migration drops these columns.
- Migration `000117` adds `charger_connection_history.replaced_open_connection`
  (this connection took over from one of the same charger that was still open;
  false for every earlier row; partial index
  `ix_charger_connection_history_replaced`) and the table `cpo_alert_settings`,
  one row per CPO that changed an office alert: on or off and the limits of the
  charger reconnecting, charger offline, connector fault, failed starts and
  unanswered dispute alerts, with their ranges in
  `chk_cpo_alert_settings_limits`. No row means the defaults. The down
  migration drops both.
- Migration `000118` adds `mail_outbox.priority` (1 to 9, default 5; the worker
  sends the lowest first; partial index `ix_mail_outbox_priority`) and adds
  `NOTIFICATION` to the template CHECK (`NOT VALID`). The down migration refuses
  while a `NOTIFICATION` mail exists.
- Migrations `000119` to `000123` add the notification centre: topic rules,
  personal choices and the Driver inbox (`000119`); messages to customers
  (`000120`; a group used by a waiting message can't be deleted); the office
  bell list, checker state and staff choices (`000121`); a CPO's own mailbox
  (`000122`); browser pop-ups (`000123`). They only add tables; each down
  migration drops its own.

## Migration Behavior

Service startup applies pending up migrations only. An explicit migration
command can apply all pending migrations or roll back only the latest migration.
The application never executes a down migration automatically.

Migrations through version ten, idempotent reapplication, and matching rollback
were verified against a disposable loopback-only PostgreSQL 17 database. The
test database and its local data directory were removed after verification.
Migration eleven has source and compilation coverage but has not run against a
disposable PostgreSQL database in the current slice because `TEST_DATABASE_URL`
is not configured.

## Authentication and Credential Tables

The second migration adds:

- user lockout, MFA, password-change, and last-login state;
- single-use `auth_challenges`;
- scope-bound `auth_sessions`;
- hashed, rotating `auth_refresh_tokens`;
- encrypted durable `mail_outbox` jobs;
- database-backed `auth_rate_limits`;
- encrypted tenant-owned `cpo_integrations`.

Session constraints distinguish platform sessions from CPO sessions. CPO
sessions require a CPO and fixed role; platform sessions permit neither.
Integration credentials are restricted to the supported provider allowlist and
are never stored in plaintext.

## CPO Provisioning and App Identity

The third migration adds:

- `users.must_change_password` for temporary-password onboarding;
- unique `cpos.app_id`;
- `cpos.app_id_mode`, constrained to `DUMMY` or `LIVE`;
- `cpos.app_id_updated_at`;
- encrypted mail-outbox templates for CPO onboarding, membership assignment,
  and password-change reminders.

Existing CPOs are backfilled with unique dummy IDs. Dummy IDs use the reserved
`cpo_dummy_` prefix. Live IDs cannot use that prefix. CPO lifecycle remains
independent from app-ID mode, and no subscription table or subscription
foreign key is introduced.

## Required CPO Registration Identity

Migration eleven strengthens the platform-owned CPO registration record:

- `gstin` becomes `NOT NULL` and retains its 15-character uppercase format
  check;
- `address`, `city`, `state`, and `pincode` lose their empty-string defaults
  and gain nonblank checks;
- the existing `uq_cpos_slug_normalized` index remains the authoritative
  case-insensitive slug uniqueness guard;
- the existing `uq_cpos_gstin_normalized` index covers every row once GSTIN is
  non-null and remains the authoritative case-insensitive GSTIN uniqueness
  guard.

The migration performs a preflight and stops if any existing CPO lacks these
values. It deliberately does not invent a GSTIN or address. Operators must
  correct incomplete records from an authoritative source before applying it.

Migration fifty-three strengthens the same durable legal-identity boundary:

- GSTIN must satisfy the Indian structural format and checksum;
- its two-digit GST registration state code must match `cpos.state`;
- `pincode` must be a six-digit Indian PIN code; and
- the checks are installed as `NOT VALID`, so existing legacy rows remain
  unchanged while new rows and updates are protected. After authoritative
  correction, run `VALIDATE CONSTRAINT` for complete database-wide validation.

`uq_cpos_gstin_normalized` remains the sole authoritative normalized GSTIN
uniqueness index. A `(gstin, business_name)` unique index would be redundant;
the database has no GST legal-name registry and therefore does not claim to
verify business-name ownership.

## Customer Signup

The fourth migration adds `customer_signup_challenges`. Pending registrations
are CPO-scoped and contain an Argon2id password hash plus HMAC-protected OTP,
never plaintext credentials. Under migration twenty, successful verification
creates the tenant-local `customers` account and its `wallet` in one
transaction without touching `users`. The migration also admits `CUSTOMER_SIGNUP_OTP` in the
encrypted mail outbox.

## Historical Customer Authentication Foundation

The fifth migration adds a nullable `auth_sessions.customer_id`, enforced
against the session CPO through a composite foreign key. The session context
constraint permits exactly:

- `PLATFORM` with no CPO, role, or customer;
- `CPO` with a CPO and the currently callable `ADMIN` role but no customer;
- `CUSTOMER` with a CPO and customer but no staff role.

It also admitted CPO-bound customer login/password-reset challenges and their
encrypted mail templates. Migration twenty supersedes the global-user parts of
this design while retaining the mail templates and public API behavior.

## CPO-Local Customer Accounts

Migration twenty is deliberately guarded by an empty-`customers` preflight;
the product decision was made before customer data existed, and the migration
refuses to guess how historical credentials should be split.

It removes `customers.user_id`, moves email/password/profile/verification/
lockout/login state onto `customers`, and enforces normalized email uniqueness
per CPO. It creates:

- `customer_auth_challenges`, with CPO/customer composite ownership, HMAC OTP,
  expiry, attempts, resend cooldown, and terminal timestamps;
- `customer_auth_sessions`, with CPO/customer composite ownership, token
  version, client metadata, expiry, and revocation state;
- `customer_auth_refresh_tokens`, with hashed one-time tokens, rotation
  lineage, reuse detection, expiry, and revocation state.

The general `auth_challenges`, `auth_sessions`, and `auth_refresh_tokens` tables
return to administrative `PLATFORM`/`CPO` use only. The customer JWT subject is
the CPO-local customer UUID. A rollback also refuses to run while customer rows
exist because independent customer credentials cannot be reconstructed as one
global identity without an explicit data-migration policy.

## Platform Operations, Workers, and Realtime

The sixth migration adds:

- `platform_events`, an append-only, monotonically ordered, retention-bounded
  event log used for superadmin UI invalidation, replay, and SSE delivery; and
- `worker_instances`, durable process-instance heartbeats and history used to
  derive `HEALTHY`, `DEGRADED`, `DISABLED`, or `STALE` operational state.

`platform_events.id` is the canonical replay and deduplication cursor. Events
are committed in the same database transaction as the state change they
announce. Their JSON payload is metadata only and must never contain passwords,
OTPs, tokens, integration credentials, or decrypted mail bodies. Expired rows
are removed by the platform-maintenance worker; authoritative business state
remains in the owning tables and must be re-fetched after an event.

Worker identity is the unique `(worker_name, instance_key)` pair. Migration
thirty-nine adds an explicit `is_current` projection with a partial unique
index: this deployment permits one current instance per logical `worker_name`.
The prior process row remains historical, while a replacement heartbeat
supersedes it atomically and a delayed old heartbeat cannot reclaim authority.
Required current workers with a non-healthy reported status or a heartbeat older
than `PLATFORM_WORKER_STALE_AFTER` make `/health/ready` unavailable. A process
that has not registered a worker row is not inferred from this table; startup
owns registration by sending an immediate heartbeat.

## Retired Platform Billing and Restored Manual Subscriptions

Migrations seven and eight historically created subscription, entitlement,
platform-invoice, and platform-payment tables. They remain unchanged because
both migrations reached the development VPS.

The ninth migration implements the approved product reversal:

- it refuses to proceed while a related subscription/invoice mail job is
  `PENDING` or `PROCESSING`;
- it removes commercial immutability triggers and moves all eleven prototype
  tables from `public` into `retired_commercial`;
- it preserves every row rather than dropping commercial history;
- it marks `subscription-lifecycle` and `billing-maintenance` worker records
  non-required and `DISABLED`, preventing stale retired workers from degrading
  readiness;
- its down migration restores the tables, triggers, and worker requirements.

Migration twelve restored the six subscription/entitlement tables. Migration
thirteen returns `subscription_plan_entitlements` and
`cpo_entitlement_overrides` to `retired_commercial` because the product does
not yet define concrete feature gates. `subscription_plans`,
`subscription_plan_versions`, `cpo_subscriptions`, and
`cpo_subscription_history` remain active in `public`. Published plan/version
snapshots are protected by the restored immutability triggers. The five
platform-billing tables remain in `retired_commercial`.

The restored subscription records are manually managed by platform
superadmins. The migration does not re-enable `subscription-lifecycle` or
`billing-maintenance`; both remain non-required and `DISABLED`. Period dates
are records only, and CPO `ACTIVE`/`SUSPENDED` lifecycle state remains the only
platform-access control.

Migration nine was verified up and down against disposable loopback PostgreSQL
17, including pending-mail refusal, preserved-row archival/restoration, and
retired-worker disable/restore behavior.

## Tariff Temporal Fallback

Migrations fifteen and thirty-seven introduced the timestamp fields and exact
one-target model. Migration forty-four replaces their no-overlap exclusion with
the actual temporal fallback policy. A tariff is structurally one of: root
(`start_date` and `end_date` null), open fallback (`start_date` only), or a
bounded half-open interval `[start_date, end_date)`. End-only and non-increasing
dates are invalid even for inactive rows.

For each enabled exact target, PostgreSQL permits one root, unique open-fallback
starts, and bounded overlap only for strict containment. It rejects crossing or
identical intervals, serializes target mutation with an advisory transaction
lock, and uses partial unique indexes for roots/open starts. The migration
preflights existing ambiguity and customer-visible hubs without an enabled hub
root; it fails instead of selecting a price arbitrarily. A Hub may become
customer-visible only while exactly one active unbounded Hub tariff remains.
UserGroup and Charger roots are optional. These timestamps govern commercial
tariff applicability, never the customer session-duration cutoff.

Migration forty-four also rejects direct updates to a tariff's `cpo_id`,
`assigned_to`, `hub_id`, `charger_id`, or `user_group_id` using null-safe
PostgreSQL comparisons. Target identity is immutable after creation, so a
direct write cannot move a root away from a customer-visible Hub or transfer a
commercial rule between exact targets.

## Hub Sanctioned Load and Independent Chargers

Before initial deployment, the base CMS migration was reconciled so
`chargers.hub_id` is nullable. This permits independent charger inventory while
the composite foreign key still prevents any non-null assignment from crossing
CPO boundaries. Migration thirty-seven permits a charger-specific tariff for an
independent same-CPO charger because a tariff now has one charger target rather
than mandatory hub context.

Migration sixteen adds `hubs.sanction_load numeric(10,2) NOT NULL DEFAULT 0`,
`chk_hubs_sanction_load`, and drops the legacy `chargers.hub_id NOT NULL`
constraint for existing deployments. The service rejects negative values before
the write and maps the database constraint to the same field-level client error.
Its rollback refuses to restore `NOT NULL` while independent chargers exist.
The former redundant OCPP-identity index migration and split sanction-load
constraint migration were removed before deployment: migration one already owns
the global OCPP identity uniqueness invariant, and migration sixteen owns the
complete sanctioned-load invariant.

Migration twenty-one adds `hubs.customer_visible boolean NOT NULL DEFAULT false`.
The CPO ADMIN hub create/update API owns this publication switch. Customer
discovery reads only `true` hubs and attached same-CPO chargers; independent
chargers and unpublished hubs remain durable CMS inventory but are not exposed
to the User App.

## CPO Superadmin Dependency

Migration ten completes the durable state required by the CPO control-plane
workflow:

- `cpos.status_reason`, `status_changed_at`, and
  `status_changed_by_user_id` retain the current manual lifecycle decision;
- `cpo_memberships.is_primary_admin` designates one responsible membership,
  enforced by a partial unique index per CPO. Current application
  orchestration normalizes that membership to `ADMIN`; dormant fixed-role enum
  values remain schema capacity for a later staff-management feature;
- existing CPOs backfill the oldest eligible staff membership as primary,
  preferring active membership status; a CPO with no eligible membership
  remains explicitly without a primary until the recovery API establishes one;
- `mail_outbox.cpo_id` and `user_id` correlate safe job metadata with the CPO
  and recipient identity without exposing the encrypted payload; and
- the `CPO_ONBOARDING_RESENT` template supports credential-free recovery.

CPO state, primary-membership changes, audit evidence, durable platform events,
session revocation, and applicable mail jobs share application-owned PostgreSQL
transactions. The database enforces uniqueness and relationship validity but
does not hide lifecycle orchestration in triggers.

The migration-ten up and down paths were executed against a disposable
loopback-only PostgreSQL 17 database. The full CPO lifecycle test covered
creation correlation, search/cursor behavior, profile replacement, reasoned
idempotent lifecycle change, administrator replacement, targeted session
revocation, credential-free resend, and platform-session isolation.
## Rating projections

Charger rating projections are not persisted columns. They are read-time
`AVG(customer_ratings.overall_rating)` and `COUNT(*)` over session-owned rows,
tenant-scoped by `cpo_id` and `charger_id`. Migration 71's
`idx_customer_ratings_charger (cpo_id, charger_id)` supports that bounded
relation; no migration was added for the rating discovery/history release.

## CoW commercial C1 (migration 000083)

Additive `cow_plan_addon_offerings` and events; `cow_subscription_addon_proposals` and events. The first is constrained to draft parent Plan versions; published child offerings are immutable, including late INSERT. The second is bound to the existing parent subscription's exact CPO, plan version and period sequence, and does not automatically roll over. Both use CAS versions and append-only events. No existing Plan/Subscription or CoW technical-grant columns change. DOWN refuses loss of any written offering/proposal/event. See `contracts/api/cow-commercial-addon-foundation.md`.

## CoW Driver login plane (migration 000084)

Additive `cow_driver_accounts` (unique `(cpo_id, email)`), `cow_driver_signup_challenges` (no longer written since `000098`), `cow_driver_auth_challenges`, `cow_driver_auth_sessions` (one live row per Driver: a new login revokes the others with `LOGGED_IN_ELSEWHERE`), `cow_driver_auth_refresh_tokens`; `chk_mail_outbox_template` widened by `DRIVER_SIGNUP_OTP`, `DRIVER_LOGIN_OTP`, `DRIVER_PASSWORD_RESET_OTP`. One open challenge per signup identity or Driver/purpose (partial unique indexes); closed signup challenges keep no password hash. No existing table changes. DOWN refuses while Driver data or Driver mail intents exist. See `contracts/api/cow-driver-authentication.md`.

## CoW Driver applications (migration 000085)

Retired by `000098` (no code reads or writes these tables any more; kept until a cleanup migration). Additive `cow_driver_applications` (versioned head row; FK `(cpo_id, driver_id)` to `cow_driver_accounts`; one open application per Driver via partial unique index on non-REJECTED/WITHDRAWN rows; unique `(cpo_id, driver_id, attempt_no)`; CHECKs for completeness after submission, reviewer on review statuses, decider on decisions, reason on ACTION_REQUIRED/REJECTED) and `cow_driver_application_events` (append-only via trigger, unique `(application_id, version)`, actor DRIVER xor CPO_STAFF). DOWN refuses while any row exists.

## CoW Driver documents (migration 000086)

Retired by `000098` (replaced by `cow_driver_labelled_documents`; kept until a cleanup migration). Additive `cow_driver_documents`: one row per (application, doc_type) with FK `(cpo_id, application_id)` to `cow_driver_applications`; doc_type DRIVING_LICENCE, EPIC, AADHAAR, PAN; status UPLOADED, VERIFIED, REJECTED with reviewer and reason CHECKs; per-type number CHECK (Aadhaar: `aadhaar_last4` only, `document_number` must be NULL; licence needs `expiry_date`); front file required, back optional, each with content type (JPEG, PNG, PDF), size up to 5 MiB, SHA-256, storage key and the encryption key ID. File bytes live encrypted on disk, not in the database. DOWN refuses while any row exists.

## CoW Driver duty (migration 000087)

Additive `cow_driver_workforce` (PK `(cpo_id, driver_id)`, FK to `cow_driver_accounts` and `(cpo_id, application_id)` to `cow_driver_applications`; status ACTIVE or SUSPENDED with suspension CHECK; version), `cow_driver_duty_sessions` (one open shift per Driver by partial unique index; `max_end_at` within 24 h of start; end reason and actor CHECKs) and `cow_duty_policies` (one row per CPO, 60 to 1440 minutes). UP backfills Drivers with an APPROVED application as ACTIVE. DOWN refuses once any shift or policy exists or a roster row changed.

## CoW fleet and Zones (migration 000088)

`chargers` gains `deployment_mode` (NOT NULL DEFAULT 'FIXED', CHECK FIXED/MOBILE) and `chk_chargers_mobile_unassigned` (MOBILE implies `hub_id IS NULL` and not customer-visible). Additive `cow_zones` (versioned head; FK `(cpo_id, gst_id)` to `gsts`; radius 100 to 200000 m; unique name per CPO case-insensitive and unique circle), `cow_zone_versions` (PK `(zone_id, version)`), `cow_service_vehicles` (registration `^[A-Z0-9]{6,12}$` unique per CPO among non-retired; ACTIVE/MAINTENANCE/RETIRED with reason and `retired_at` CHECKs), `cow_units` (FKs to vans, `chargers` and `cow_zones` by `(cpo_id, id)`; live-only partial unique van, charger and code; Zone/mode/assigned-at/assigned-by all-or-none; RETIRED has no Zone) and `cow_unit_history` (PK `(unit_id, version)`). DOWN refuses once any Zone, van or Unit exists or any charger is MOBILE.

## CoW Unit position and battery (migration 000089)

Additive `cow_unit_telemetry` (append-only readings of a CoW Unit): `source` MANUAL_OPERATOR (with `recorded_by_user_id`) or DRIVER_APP (with `recorded_by_driver_id`, FK `(cpo_id, recorded_by_driver_id)` to `cow_driver_accounts`); `observed_at` and `recorded_at` (`observed_at <= recorded_at + 2 minutes`); optional position (`latitude`, `longitude`, `accuracy_meters`, all-or-none, not `0,0`) with the covering Zone (`zone_id`, `zone_version`, FKs to `cow_zones` and `cow_zone_versions`); optional battery (`battery_percent` 0 to 100, `battery_kwh` 0 to `battery_capacity_kwh`, all-or-none); at least one of the two; optional `note`. FK `(cpo_id, unit_id)` to `cow_units`. Indexes for history and for latest position / latest battery. No existing table changes. DOWN refuses once any reading exists.

## CoW Driver-to-Unit assignment (migration 000090)

Additive `cow_unit_driver_assignments`: `unit_id` (FK `(cpo_id, unit_id)` to `cow_units`), `driver_id` (FK `(cpo_id, driver_id)` to `cow_driver_workforce`), `assigned_at`, `assigned_by_user_id`, optional `note`; ended rows carry `ended_at`, `end_reason` (`UNASSIGNED` with `ended_by_user_id`, `UNIT_RETIRED`, `DRIVER_SUSPENDED`) and optional `end_note`. Partial unique indexes keep one live (`ended_at IS NULL`) row per Unit and per Driver. DOWN refuses once any row exists.

## CoW Zone pricing (migration 000091)

Additive `cow_zone_price_sheets` (one per Zone + channel FIXED/ROAMING + optional `user_group_id`; partial unique indexes for the default and each group; default always ACTIVE), `cow_zone_price_versions` (immutable, `effective_from`, `price_type`/`units` shape CHECK, ROAMING energy-only CHECK, `transport_fee`/`visit_fee` only on ROAMING defaults), `cow_zone_price_slabs` (`from_meters`, nullable `to_meters`, `minimum_charge`), `cow_roaming_policies` (CPO-wide `zone_id` NULL always ACTIVE, or Zone override) and `cow_roaming_policy_versions`. `tariffs` is unchanged. DOWN refuses once any sheet or policy exists.

## Charger usage scope (migration 000092)

`chargers.usage_scope varchar(10) NOT NULL DEFAULT 'ANY'` with `chk_chargers_usage_scope` (ANY, HUB_ONLY, COW_ONLY), `chk_chargers_usage_scope_hub_only` (HUB_ONLY is never MOBILE) and `chk_chargers_usage_scope_cow_only` (COW_ONLY has no hub and is never customer-visible), plus partial index `ix_chargers_cpo_usage_scope`. Every existing row becomes ANY. DOWN refuses once any charger is tagged HUB_ONLY or COW_ONLY. See `contracts/api/charger-usage-scope.md`.

## CoW Fixed charging (migration 000093)

`chargers_active_requires_hub` becomes `status <> 'ACTIVE' OR hub_id IS NOT NULL OR deployment_mode = 'MOBILE'`. `charging_start_intents`: `tariff_id` nullable; new `charging_site_kind varchar(16) NOT NULL DEFAULT 'HUB'` (HUB, COW_ZONE), `cow_unit_id`, `cow_zone_id`, `cow_zone_version`, `cow_price_sheet_id`, `cow_price_version`, `service_location_snapshot jsonb`; `chk_charging_start_intents_site_shape` (HUB: tariff set, CoW fields NULL; COW_ZONE: tariff NULL, every CoW field set, object snapshot); tenant FKs to `cow_units`, `cow_zones`, `cow_zone_price_sheets`; index `ix_charging_start_intents_cow_unit`. `charging_sessions.tariff_id` nullable with `chk_charging_sessions_tariff_or_intent`. DOWN refuses once a COW_ZONE intent, a NULL-tariff session or an ACTIVE hubless charger exists. See `contracts/api/cow-fixed-charging.md`.

## Negative wallet balance (migration 000094)

Drops `chk_wallets_balance` (`balance >= 0`) so a charging session that cost more than its wallet hold is debited in full and the wallet may go negative (ADR 0018 rule 19). Only charging settlement debits a wallet; Razorpay recharge only credits it. A negative balance refuses new starts through the existing CPO minimum-balance check. DOWN refuses while any wallet balance is negative.

## Stuck-session close (migration 000095)

`charging_sessions` gains `last_hal_fact_at` (CMS clock of the last accepted start, meter or SoC fact; open rows backfilled from the newest of start, meter and SoC times), the close record `closed_by` (AUTO_STUCK, CUSTOMER, CPO_STAFF), `closed_at`, `close_reason`, `closed_by_actor_id`, `close_timeout_minutes`, and what the charger reported after a CMS close: `late_meter_stop_wh`, `late_completed_at`, `late_amount`, `late_status` (CONFIRMED_NO_EXTRA, BILLED, RECONCILIATION_REQUIRED, LOWER_METER). CHECKs keep the close record all-or-none and late values only on closed rows. Partial indexes `idx_charging_sessions_stuck_scan` (open sessions by `last_hal_fact_at`) and `idx_charging_sessions_closed_unconfirmed`. `settings.stuck_session_timeout_minutes integer NOT NULL DEFAULT 30` with `chk_settings_stuck_session_timeout` (10 to 240). DOWN refuses once any session was closed by CMS (ADR 0018 rules 21 and 22).

## CoW FIXED spot (migration 000096)

Additive append-only `cow_unit_fixed_spots`: `id`, `cpo_id`, `unit_id` (FK `(cpo_id, unit_id)` to `cow_units`), `action` (SET, CLEAR), `actor` (DRIVER with `driver_id`, FK `(cpo_id, driver_id)` to `cow_driver_accounts`, and no `reason`; OFFICE with `user_id` and a `reason` of at least 3 characters), and for SET rows: `duty_session_id` (FK to `cow_driver_duty_sessions`), `assignment_id` (FK to `cow_unit_driver_assignments`), `unit_version`, `zone_id` + `zone_version` (FKs to `cow_zones` and `cow_zone_versions`), `latitude`, `longitude`, optional `accuracy_meters` (above 0, at most 100000), `label` (3 to 80 characters) and `reading_id` (FK to `cow_unit_telemetry`, present exactly when the actor is DRIVER). CLEAR rows carry none of these. Index `ix_cow_unit_fixed_spots_unit` `(cpo_id, unit_id, created_at DESC, id DESC)`. A spot counts only while its shift, assignment, Unit state, Zone and mode still match (worked out on read; see `contracts/api/cow-fixed-charging.md`). No existing table changes. DOWN drops the table.

## CoW Driver mode switch (migration 000097)

`cow_driver_workforce` gains `mode_switch_allowed` (boolean NOT NULL DEFAULT true; every existing Driver starts allowed), `mode_switch_changed_at` and `mode_switch_changed_by_user_id` (FK to `users`; both null until staff first change it, CHECK both or neither). `cow_units` gains `updated_by_driver_id` and `cow_unit_history` gains `changed_by_driver_id` (each FK `(cpo_id, id)` to `cow_driver_accounts`); `updated_by_user_id` / `changed_by_user_id` became nullable, and a CHECK keeps exactly one actor per row. `cow_unit_history.change` allows `MODE_CHANGED`, and a CHECK makes it exactly the Driver rows. DOWN refuses once any Driver row exists in `cow_units` or `cow_unit_history`; otherwise it drops the columns (and the toggle values).

## CoW CPO-managed Driver onboarding (migration 000098)

CPO staff create Drivers; Driver self-signup and the application flow are retired, but their tables (`cow_driver_signup_challenges`, `cow_driver_applications`, `cow_driver_application_events`, `cow_driver_documents`) are left untouched for a later cleanup. `cow_driver_workforce.application_id` became nullable, with `chk_cow_driver_workforce_origin`: a row without an application names its staff creator in `activated_by_user_id`. Additive `cow_driver_profiles` (PK `(cpo_id, driver_id)`, FK to `cow_driver_accounts`): optional legal name, date of birth, address (line 1 and 2, city, state, 6-digit PIN), emergency contact name and phone, driving experience (0 to 60), `version`, `updated_by_user_id`. Additive `cow_driver_labelled_documents` (FK `(cpo_id, driver_id)` to `cow_driver_accounts`): many per Driver, required free-text `label` (up to 100 characters), optional `doc_type` preset (DRIVING_LICENCE, EPIC, AADHAAR, PAN) whose number rules match the old documents but with the number optional, optional free-text `document_number` without a preset, optional `expiry_date`, Aadhaar `aadhaar_last4` only (never a full number); front file required, back optional, same encrypted-file columns and limits as `cow_driver_documents`; `uploaded_by_user_id`. Index `(cpo_id, driver_id, created_at DESC, id DESC)`. DOWN refuses once any staff-created roster row, profile or labelled document exists.

## Operational event Driver scope (migration 000099)

`operational_events` gains nullable `driver_id` (FK `(cpo_id, driver_id)` to `cow_driver_accounts`, so the Driver is always of the event's CPO) and partial index `ix_operational_events_driver_cursor` `(driver_id, id)` where set. The column is never serialized. A Driver-scoped event reaches a customer feed only when it is also scoped to that customer (see `contracts/realtime/operational-events.md`). DOWN drops the index, key and column.

## CoW Driver notice marks (migration 000100)

`cow_driver_duty_sessions` gains three nullable `timestamptz` columns written only by the duty-limit worker: `end_warning_sent_at` (the 15-minute shift-end warning, once per shift), `charge_reminded_at` and `location_reminded_at` (last stale van charge or location reminder, so a reminder repeats at most every 30 minutes). NULL means never sent. DOWN drops them.

## Charging stop acceptance (migration 000101)

`charging_sessions` gains `stop_accepted_at` and `stop_accepted_meter_wh` (the first time the charger accepted a stop and the meter then; set once, both or neither, meter at or above `meter_start_wh`), `stop_ignored_at` (the charger kept charging after accepting, or later no longer knew the charge; needs an acceptance) and `meter_changed_at` (CMS clock of the last rising meter reading; open rows backfilled from `meter_observed_at`). When `stop_ignored_at` is set, billing ends at the accepted meter and time; `meter_stop_wh` and `end_time` are the billed values and `latest_meter_wh` keeps the charger's last reading (ADR 0018 rule 23). DOWN drops the columns and their CHECKs.

## Maps provider setting (migration 000102)

Backend-only tables for the ROAMING road-distance plug (`src/maps`, ADR 0018 rules 5, 11 and 28); no HTTP route reads or writes them. `maps_provider_setting` is a single row (`id = 1` by CHECK): `provider` (lower-case name, CHECK `^[a-z][a-z0-9_]{1,39}$`), optional `monthly_free_quota` (positive; NULL = no quota to watch), `version`, `changed_by`, `changed_at`. The migration seeds `dummy` (straight line x 1.4 at 20 km/h). `maps_provider_changes` keeps every change made with `cmd/maps-provider` (version, old and new provider and quota, who, reason, the test call's metres). `maps_usage_months` (PK `(provider, month)`, `month` the first day of a UTC month) counts lookups (`elements`: matrix elements plus single routes), `calls` and `failed_calls`, and `alert_sent_at` for the one 80% quota alert per provider and month. No distance, position or customer is stored; reused answers live only in server memory. DOWN drops the three tables.

## CoW ROAMING bookings (migration 000103)

Written by the van booking routes and the `roaming-booking-due` worker (`src/roaming`, `contracts/api/cow-roaming-booking.md`; ADR 0018). `cow_roaming_settings`: ROAMING CPO settings, one optional CPO-wide row (`zone_id` NULL) and optional per-Zone rows (unique per scope), every value nullable ("not set here": Zone row, then CPO-wide row, then the code default in `src/cowpricing/roaming_settings.go`): `loss_percent` (0 to 30), `spare_floor_wh` (G1), `minimum_charge_check` and `minimum_charge_margin_percent` (MC1), `offer_seconds` (30 to 600), `gps_interval_seconds`, `gps_stale_seconds`, `shift_start_battery_percent`, `same_answer_seconds`, `customer_lookups`, `customer_lookup_window_minutes`; `cow_roaming_setting_versions` keeps each version's values. `cow_roaming_bookings`: one customer request in one Zone (`kind` only `NOW`, window columns always NULL), `status` (`PICKING`, `OFFERED`, `ACCEPTED`, `EN_ROUTE`, `ARRIVED`, `CHARGING`, then closed `COMPLETED`, `CANCELLED`, `NO_SHOW`, `ABANDONED`, `FAILED` with `closed_at` and `close_reason`), copied car and address (`vehicle_snapshot`, `address_snapshot`; `vehicle_id`, `address_id` only say where they came from), a required pin, `due_at` for the next timed step, one open booking per customer (`uq_cow_roaming_bookings_open_customer`), wallet FK to the customer's own wallet. `cow_roaming_booking_vans`: each van tried (`given_by` `CUSTOMER` or `OFFICE` with the staff user), `state` (`OFFERED`, `ACCEPTED`, `DECLINED`, `EXPIRED`, `CANCELLED`, `ENDED`), offer times, optional decline reason, set-off position, arrival, and the frozen quote (maps provider and setting version, price sheet version, slab, M, F, price per kWh, Spare, hold amount, `quote_snapshot`); road metres and minutes only when `maps_may_store_distance`. A live row (`OFFERED` or `ACCEPTED`) is unique per Unit: it is what makes a van "in an open booking". A booking may have several `OFFERED` rows (one request to several vans) but at most one `ACCEPTED` row (`000104`). `cow_roaming_booking_holds`: one reducible hold per booking (`HELD`, `RELEASED` with amount 0, `CAPTURED`); `cow_roaming_booking_hold_changes` records every change. `charging_start_intents` and `charging_sessions` gain nullable `roaming_booking_id` (FK `(cpo_id, customer_id, roaming_booking_id)`, so only the same customer's booking), NULL for every hub and FIXED row; never serialized. DOWN refuses once a booking or settings row exists.

Migration 000104 (pick, hold and offer): `cow_roaming_bookings` gains `last_outcome` (`DECLINED`, `EXPIRED`, `DRIVER_RELEASED`, `DRIVER_OFF_SHIFT`: why the customer is back at the van list), the customer's 6-digit code sealed with the server credential key (`code_ciphertext`, `code_key_id`, both set or both NULL; never plain text) and `code_failed_attempts`, `code_locked_until` (for the code check at the van, not used yet). `cow_roaming_settings.multi_offer_max_vans` (1 to 10, code default 5): how many vans one request may name. `cow_roaming_booking_requests` keeps each booking tap's `Idempotency-Key` (per CPO and customer, action `CREATE` or `PICK`, the booking it made) so a retried tap answers the same booking. DOWN refuses while a booking has several live van rows.

Migration 000105 (trip, fees and money close): `cow_roaming_bookings` gains `waiting_told_at` and `stuck_told_at` (the customer was told the Driver is waiting; the office was told nothing happened 30 minutes after the no-show wait), `cannot_charge_reason` (`WRONG_VEHICLE`, `WRONG_CONNECTOR`, `CAR_FULL`, `CHARGER_FAULT`, `WRONG_VAN`), the bill (`bill_status` `PENDING` / `BILLED` / `FREE`, NULL for bookings closed without one; `bill_reason` `EN_ROUTE_CANCEL`, `DOOR_CANCEL`, `NO_SHOW`, `CANNOT_CHARGE`, `CHARGED`, `CHARGED_FAULT`, `FREE`; `bill_base`, `bill_gst_percent`, `bill_gst`, `bill_total`, `billed_wh`, `billed_at`; `fee_slab_ordinal`, `fee_road_meters` (only when the maps company allows keeping it), `fee_without_maps`; `bill_next_try_at` and `bill_retry_until` while an en-route fee waits for the road distance; `wallet_transaction_id`, the debit), and the charging-step columns `restart_until`, `failed_starts`, `stopped_by` (`CUSTOMER`, `DRIVER`, `OFFICE`; unused until charging under a booking). `cow_roaming_booking_vans` gains `cable_stowed_at` and `moved_early_at` (charging step). `wallet_transactions.roaming_booking_id` (nullable, FK to the booking) marks a booking debit; a booking debit has no `payments` row. `cow_roaming_booking_invoices` (one per paid booking, number from the shared `invoice_number_sequences` series, immutable `snapshot`, optional `logo_sha256` FK to `invoice_assets`, same generation states and READY checks as charging invoices) and `cow_roaming_booking_invoice_deliveries` (one email per invoice, same states as `invoice_deliveries`). DOWN refuses once a booking was billed.

Migration 000106 (charging under a booking): `cow_roaming_bookings` gains `stop_reason` (the Driver's stop reason: `CUSTOMER_ASKED`, `CHARGER_FAULT`, `VAN_BATTERY_LOW`, `SAFETY`, `OTHER`; set only when `stopped_by` is `DRIVER`) and `stop_note` (required with `OTHER`, NULL otherwise). The rest of charging under a booking uses columns that already exist: `restart_until`, `failed_starts`, `stopped_by` (stamped at the first stop: `CUSTOMER` by the app's stop, `DRIVER` by the Driver's stop, `OFFICE` or `CUSTOMER` read from the charge's close), the van row's `cable_stowed_at` and `moved_early_at`, `bill_reason` `CHARGED` / `CHARGED_FAULT` with `billed_wh`, the start intent's and session's `roaming_booking_id` (the start is recorded as a `COW_ZONE` start). A late charger reading after the bill is one more wallet debit with the booking id (idempotency key `roaming-booking-late-<session id>`), and the session's `late_status` becomes `BILLED` or `CONFIRMED_NO_EXTRA`. The down migration refuses while any stop reason is set.
