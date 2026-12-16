-- CoW ROAMING bookings: tables only (ADR 0018 rules 5 to 20, 25 to 31).
-- Nothing writes these tables yet; the booking flow fills them slice by
-- slice. Every change to existing tables is a new nullable column, so every
-- existing row stays valid and every existing query answers as before.
--
-- Shape (slot seams of plans/roaming-slots.md):
--   * a booking (one customer request, paid once) is separate from the vans
--     tried for it (S1); each van row records how the van was given (S9) and
--     freezes its own quote (S2);
--   * a booking has a kind, only NOW for now, and empty window columns (S4);
--   * the booking hold is its own reducible row with a change history (S3);
--   * timed steps (offer expiry, idle abandon, no-show) use one due_at per
--     booking for a due-row worker (S7);
--   * the van is busy for rule 2 exactly while it has a live van row (S6).

-- ROAMING settings: CPO-wide row (zone_id NULL) and optional per-Zone rows.
-- A NULL column means "not set here": the Zone row falls back to the
-- CPO-wide row, which falls back to the code default (src/roaming). No row
-- is needed for the defaults.
CREATE TABLE cow_roaming_settings (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    zone_id uuid,
    -- Spare = latest van battery x (1 - loss) (rule "Spare", default 10%).
    loss_percent numeric(5,2),
    -- G1: least Spare for a van to be listed (rule 6, default 10 kWh).
    spare_floor_wh bigint,
    -- MC1: Spare must buy at least M at the customer's price plus a margin
    -- (rule 6, default on, 0%).
    minimum_charge_check boolean,
    minimum_charge_margin_percent numeric(5,2),
    -- Driver offer length (rule 8, default 2 minutes).
    offer_seconds integer,
    -- Driver GPS cadence and the age that hides a van (rule 29, 60 s, 5 min).
    gps_interval_seconds integer,
    gps_stale_seconds integer,
    -- Advisory "start your shift above X%" (rule 30, default 80%).
    shift_start_battery_percent integer,
    -- Maps lookup caps (rule 28): reuse a same van and pin answer under N
    -- seconds even on a tap; at most N fresh lookups per customer per window.
    same_answer_seconds integer,
    customer_lookups integer,
    customer_lookup_window_minutes integer,
    version bigint NOT NULL,
    created_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    updated_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT uq_cow_roaming_settings_cpo_id_id UNIQUE (cpo_id, id),
    CONSTRAINT fk_cow_roaming_settings_zone FOREIGN KEY (cpo_id, zone_id)
        REFERENCES cow_zones(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_roaming_settings_loss CHECK (loss_percent IS NULL OR loss_percent BETWEEN 0 AND 30),
    CONSTRAINT chk_cow_roaming_settings_floor CHECK (spare_floor_wh IS NULL OR spare_floor_wh BETWEEN 0 AND 500000),
    CONSTRAINT chk_cow_roaming_settings_margin CHECK (minimum_charge_margin_percent IS NULL OR minimum_charge_margin_percent BETWEEN 0 AND 100),
    CONSTRAINT chk_cow_roaming_settings_offer CHECK (offer_seconds IS NULL OR offer_seconds BETWEEN 30 AND 600),
    CONSTRAINT chk_cow_roaming_settings_gps CHECK (
        (gps_interval_seconds IS NULL OR gps_interval_seconds BETWEEN 15 AND 600)
        AND (gps_stale_seconds IS NULL OR gps_stale_seconds BETWEEN 60 AND 3600)),
    CONSTRAINT chk_cow_roaming_settings_shift_battery CHECK (shift_start_battery_percent IS NULL OR shift_start_battery_percent BETWEEN 0 AND 100),
    CONSTRAINT chk_cow_roaming_settings_caps CHECK (
        (same_answer_seconds IS NULL OR same_answer_seconds BETWEEN 10 AND 300)
        AND (customer_lookups IS NULL OR customer_lookups BETWEEN 1 AND 100)
        AND (customer_lookup_window_minutes IS NULL OR customer_lookup_window_minutes BETWEEN 1 AND 60)),
    CONSTRAINT chk_cow_roaming_settings_version CHECK (version > 0)
);
CREATE UNIQUE INDEX uq_cow_roaming_settings_cpo_default ON cow_roaming_settings (cpo_id) WHERE zone_id IS NULL;
CREATE UNIQUE INDEX uq_cow_roaming_settings_zone ON cow_roaming_settings (cpo_id, zone_id) WHERE zone_id IS NOT NULL;

-- Every version of a settings row, for audit and for pinning in a quote.
CREATE TABLE cow_roaming_setting_versions (
    settings_id uuid NOT NULL,
    version bigint NOT NULL,
    cpo_id uuid NOT NULL,
    zone_id uuid,
    values_snapshot jsonb NOT NULL,
    changed_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    changed_at timestamptz NOT NULL,
    PRIMARY KEY (settings_id, version),
    CONSTRAINT fk_cow_roaming_setting_versions_settings FOREIGN KEY (cpo_id, settings_id)
        REFERENCES cow_roaming_settings(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_roaming_setting_versions_snapshot CHECK (jsonb_typeof(values_snapshot) = 'object'),
    CONSTRAINT chk_cow_roaming_setting_versions_version CHECK (version > 0)
);

-- A booking: one customer request in one Zone, paid once when it resolves.
-- One open booking per customer (closed_at NULL). The car and the address
-- are copied at booking (they may be kept on this booking only); the ids
-- only say where they came from. The pin is required (an address without a
-- pin cannot be quoted).
CREATE TABLE cow_roaming_bookings (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    customer_id uuid NOT NULL,
    wallet_id uuid NOT NULL,
    zone_id uuid NOT NULL,
    kind varchar(10) NOT NULL,
    window_starts_at timestamptz,
    window_ends_at timestamptz,
    status varchar(20) NOT NULL,
    status_changed_at timestamptz NOT NULL,
    vehicle_id uuid REFERENCES vehicles(id) ON UPDATE CASCADE ON DELETE SET NULL,
    vehicle_snapshot jsonb NOT NULL,
    address_id uuid REFERENCES cow_customer_addresses(id) ON UPDATE CASCADE ON DELETE SET NULL,
    address_snapshot jsonb NOT NULL,
    service_latitude numeric(10,7) NOT NULL,
    service_longitude numeric(10,7) NOT NULL,
    -- Next timed step for the due-row worker (offer expiry, idle abandon,
    -- no-show); NULL when nothing is due.
    due_at timestamptz,
    closed_at timestamptz,
    close_reason varchar(40),
    version bigint NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT uq_cow_roaming_bookings_cpo_id_id UNIQUE (cpo_id, id),
    CONSTRAINT uq_cow_roaming_bookings_customer_identity UNIQUE (cpo_id, customer_id, id),
    CONSTRAINT fk_cow_roaming_bookings_customer FOREIGN KEY (cpo_id, customer_id)
        REFERENCES customers(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_roaming_bookings_wallet FOREIGN KEY (cpo_id, customer_id, wallet_id)
        REFERENCES wallets(cpo_id, customer_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_roaming_bookings_zone FOREIGN KEY (cpo_id, zone_id)
        REFERENCES cow_zones(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    -- Only bookings for now exist; a later kind brings its window.
    CONSTRAINT chk_cow_roaming_bookings_kind CHECK (kind = 'NOW' AND window_starts_at IS NULL AND window_ends_at IS NULL),
    CONSTRAINT chk_cow_roaming_bookings_status CHECK (status IN (
        'PICKING', 'OFFERED', 'ACCEPTED', 'EN_ROUTE', 'ARRIVED', 'CHARGING',
        'COMPLETED', 'CANCELLED', 'NO_SHOW', 'ABANDONED', 'FAILED')),
    CONSTRAINT chk_cow_roaming_bookings_closed CHECK (
        (status IN ('COMPLETED', 'CANCELLED', 'NO_SHOW', 'ABANDONED', 'FAILED')
            AND closed_at IS NOT NULL AND close_reason IS NOT NULL AND btrim(close_reason) <> '' AND due_at IS NULL)
        OR (status NOT IN ('COMPLETED', 'CANCELLED', 'NO_SHOW', 'ABANDONED', 'FAILED')
            AND closed_at IS NULL AND close_reason IS NULL)),
    CONSTRAINT chk_cow_roaming_bookings_snapshots CHECK (
        jsonb_typeof(vehicle_snapshot) = 'object' AND jsonb_typeof(address_snapshot) = 'object'),
    CONSTRAINT chk_cow_roaming_bookings_pin CHECK (
        service_latitude BETWEEN -90 AND 90 AND service_longitude BETWEEN -180 AND 180),
    CONSTRAINT chk_cow_roaming_bookings_version CHECK (version > 0)
);
CREATE UNIQUE INDEX uq_cow_roaming_bookings_open_customer ON cow_roaming_bookings (cpo_id, customer_id) WHERE closed_at IS NULL;
CREATE INDEX ix_cow_roaming_bookings_due ON cow_roaming_bookings (due_at) WHERE due_at IS NOT NULL;
CREATE INDEX ix_cow_roaming_bookings_zone_open ON cow_roaming_bookings (cpo_id, zone_id, created_at DESC) WHERE closed_at IS NULL;
CREATE INDEX ix_cow_roaming_bookings_customer_page ON cow_roaming_bookings (cpo_id, customer_id, created_at DESC, id DESC);

-- The vans tried for a booking, one row per pick or office assignment. A
-- live row (OFFERED or ACCEPTED) locks its van: at most one live row per van
-- and per booking. The van is "in an open booking" (rule 2 unit_busy, rule 6
-- eligibility) exactly while it has a live row. Each row freezes the quote it
-- was offered at: slab and price always; road km and minutes only when the
-- maps provider allows storing them (rule 11).
CREATE TABLE cow_roaming_booking_vans (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    booking_id uuid NOT NULL,
    unit_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    -- How the van was given: the customer's pick, or CPO staff (rule 9).
    given_by varchar(10) NOT NULL,
    given_by_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    state varchar(12) NOT NULL,
    offered_at timestamptz NOT NULL,
    offer_expires_at timestamptz NOT NULL,
    responded_at timestamptz,
    decline_reason varchar(500),
    -- Set off: the van position frozen for the en-route cancel (rule 11).
    dispatched_at timestamptz,
    dispatch_latitude numeric(10,7),
    dispatch_longitude numeric(10,7),
    arrived_at timestamptz,
    ended_at timestamptz,
    end_reason varchar(40),
    -- Frozen quote. maps_* name the provider answer it used.
    maps_provider varchar(40) NOT NULL,
    maps_setting_version bigint NOT NULL,
    maps_may_store_distance boolean NOT NULL,
    road_distance_meters integer,
    road_duration_seconds integer,
    cow_price_sheet_id uuid NOT NULL,
    cow_price_version bigint NOT NULL,
    slab_ordinal smallint NOT NULL,
    minimum_charge numeric(12,2) NOT NULL,
    visit_fees numeric(12,2) NOT NULL,
    price_per_kwh numeric(12,4) NOT NULL,
    currency char(3) NOT NULL,
    spare_wh bigint NOT NULL,
    hold_amount numeric(14,2) NOT NULL,
    -- Everything else the quote used (GST, Roaming policy and settings
    -- versions, group override), for audit and the close.
    quote_snapshot jsonb NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT uq_cow_roaming_booking_vans_cpo_id_id UNIQUE (cpo_id, id),
    CONSTRAINT fk_cow_roaming_booking_vans_booking FOREIGN KEY (cpo_id, booking_id)
        REFERENCES cow_roaming_bookings(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_roaming_booking_vans_unit FOREIGN KEY (cpo_id, unit_id)
        REFERENCES cow_units(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_roaming_booking_vans_driver FOREIGN KEY (cpo_id, driver_id)
        REFERENCES cow_driver_accounts(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_roaming_booking_vans_price_sheet FOREIGN KEY (cpo_id, cow_price_sheet_id)
        REFERENCES cow_zone_price_sheets(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_roaming_booking_vans_given_by CHECK (
        (given_by = 'CUSTOMER' AND given_by_user_id IS NULL)
        OR (given_by = 'OFFICE' AND given_by_user_id IS NOT NULL)),
    CONSTRAINT chk_cow_roaming_booking_vans_state CHECK (state IN ('OFFERED', 'ACCEPTED', 'DECLINED', 'EXPIRED', 'CANCELLED', 'ENDED')),
    CONSTRAINT chk_cow_roaming_booking_vans_offer CHECK (offer_expires_at > offered_at),
    CONSTRAINT chk_cow_roaming_booking_vans_response CHECK (
        (state = 'OFFERED' AND responded_at IS NULL)
        OR (state IN ('ACCEPTED', 'DECLINED') AND responded_at IS NOT NULL)
        OR state IN ('EXPIRED', 'CANCELLED', 'ENDED')),
    CONSTRAINT chk_cow_roaming_booking_vans_decline_reason CHECK (
        decline_reason IS NULL OR (state = 'DECLINED' AND btrim(decline_reason) <> '')),
    CONSTRAINT chk_cow_roaming_booking_vans_dispatch CHECK (
        (dispatched_at IS NULL AND dispatch_latitude IS NULL AND dispatch_longitude IS NULL)
        OR (dispatched_at IS NOT NULL AND dispatch_latitude IS NOT NULL AND dispatch_longitude IS NOT NULL
            AND dispatch_latitude BETWEEN -90 AND 90 AND dispatch_longitude BETWEEN -180 AND 180)),
    CONSTRAINT chk_cow_roaming_booking_vans_arrival CHECK (arrived_at IS NULL OR dispatched_at IS NOT NULL),
    CONSTRAINT chk_cow_roaming_booking_vans_end CHECK (
        (state IN ('OFFERED', 'ACCEPTED') AND ended_at IS NULL AND end_reason IS NULL)
        OR (state NOT IN ('OFFERED', 'ACCEPTED') AND ended_at IS NOT NULL AND end_reason IS NOT NULL AND btrim(end_reason) <> '')),
    CONSTRAINT chk_cow_roaming_booking_vans_road CHECK (
        maps_may_store_distance OR (road_distance_meters IS NULL AND road_duration_seconds IS NULL)),
    CONSTRAINT chk_cow_roaming_booking_vans_amounts CHECK (
        road_distance_meters IS NULL OR road_distance_meters >= 0),
    CONSTRAINT chk_cow_roaming_booking_vans_money CHECK (
        minimum_charge >= 0 AND visit_fees >= 0 AND price_per_kwh >= 0 AND hold_amount >= 0
        AND spare_wh >= 0 AND slab_ordinal BETWEEN 1 AND 20 AND currency = 'INR'),
    CONSTRAINT chk_cow_roaming_booking_vans_snapshot CHECK (jsonb_typeof(quote_snapshot) = 'object')
);
CREATE UNIQUE INDEX uq_cow_roaming_booking_vans_live_unit ON cow_roaming_booking_vans (cpo_id, unit_id) WHERE state IN ('OFFERED', 'ACCEPTED');
CREATE UNIQUE INDEX uq_cow_roaming_booking_vans_live_booking ON cow_roaming_booking_vans (cpo_id, booking_id) WHERE state IN ('OFFERED', 'ACCEPTED');
CREATE INDEX ix_cow_roaming_booking_vans_booking ON cow_roaming_booking_vans (cpo_id, booking_id, offered_at DESC, id DESC);
CREATE INDEX ix_cow_roaming_booking_vans_driver ON cow_roaming_booking_vans (cpo_id, driver_id, offered_at DESC, id DESC);

-- The booking's wallet hold: one row per booking whose amount can grow on a
-- new pick, shrink, be released and captured. wallet_holds (one per start
-- intent) is untouched; a start under a booking gets its own wallet hold row.
CREATE TABLE cow_roaming_booking_holds (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    customer_id uuid NOT NULL,
    booking_id uuid NOT NULL,
    wallet_id uuid NOT NULL,
    amount numeric(14,2) NOT NULL,
    currency char(3) NOT NULL,
    status varchar(10) NOT NULL,
    version bigint NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT uq_cow_roaming_booking_holds_booking UNIQUE (cpo_id, booking_id),
    CONSTRAINT uq_cow_roaming_booking_holds_cpo_id_id UNIQUE (cpo_id, id),
    CONSTRAINT fk_cow_roaming_booking_holds_booking FOREIGN KEY (cpo_id, customer_id, booking_id)
        REFERENCES cow_roaming_bookings(cpo_id, customer_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_roaming_booking_holds_wallet FOREIGN KEY (cpo_id, customer_id, wallet_id)
        REFERENCES wallets(cpo_id, customer_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_roaming_booking_holds_status CHECK (status IN ('HELD', 'RELEASED', 'CAPTURED')),
    -- A released hold holds nothing.
    CONSTRAINT chk_cow_roaming_booking_holds_amount CHECK (amount >= 0 AND (status <> 'RELEASED' OR amount = 0)),
    CONSTRAINT chk_cow_roaming_booking_holds_currency CHECK (currency = 'INR'),
    CONSTRAINT chk_cow_roaming_booking_holds_version CHECK (version > 0)
);
CREATE INDEX ix_cow_roaming_booking_holds_wallet_held ON cow_roaming_booking_holds (wallet_id) WHERE status = 'HELD';

-- Every change of a booking hold.
CREATE TABLE cow_roaming_booking_hold_changes (
    id bigserial PRIMARY KEY,
    cpo_id uuid NOT NULL,
    hold_id uuid NOT NULL,
    hold_version bigint NOT NULL,
    change varchar(10) NOT NULL,
    old_amount numeric(14,2) NOT NULL,
    new_amount numeric(14,2) NOT NULL,
    booking_van_id uuid,
    reason varchar(200) NOT NULL,
    changed_at timestamptz NOT NULL,
    CONSTRAINT uq_cow_roaming_booking_hold_changes_version UNIQUE (hold_id, hold_version),
    CONSTRAINT fk_cow_roaming_booking_hold_changes_hold FOREIGN KEY (cpo_id, hold_id)
        REFERENCES cow_roaming_booking_holds(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_roaming_booking_hold_changes_van FOREIGN KEY (cpo_id, booking_van_id)
        REFERENCES cow_roaming_booking_vans(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_roaming_booking_hold_changes_change CHECK (change IN ('PLACED', 'RESIZED', 'RELEASED', 'CAPTURED')),
    CONSTRAINT chk_cow_roaming_booking_hold_changes_amounts CHECK (old_amount >= 0 AND new_amount >= 0),
    CONSTRAINT chk_cow_roaming_booking_hold_changes_reason CHECK (btrim(reason) <> '')
);

-- The booking a charging start or session belongs to (rule 18). NULL for
-- every hub and FIXED start, so nothing existing changes.
ALTER TABLE charging_start_intents
    ADD COLUMN roaming_booking_id uuid,
    ADD CONSTRAINT fk_charging_start_intents_roaming_booking FOREIGN KEY (cpo_id, customer_id, roaming_booking_id)
        REFERENCES cow_roaming_bookings(cpo_id, customer_id, id) ON UPDATE CASCADE ON DELETE RESTRICT;
CREATE INDEX ix_charging_start_intents_roaming_booking ON charging_start_intents (roaming_booking_id) WHERE roaming_booking_id IS NOT NULL;

ALTER TABLE charging_sessions
    ADD COLUMN roaming_booking_id uuid,
    ADD CONSTRAINT fk_charging_sessions_roaming_booking FOREIGN KEY (cpo_id, customer_id, roaming_booking_id)
        REFERENCES cow_roaming_bookings(cpo_id, customer_id, id) ON UPDATE CASCADE ON DELETE RESTRICT;
CREATE INDEX ix_charging_sessions_roaming_booking ON charging_sessions (roaming_booking_id) WHERE roaming_booking_id IS NOT NULL;
