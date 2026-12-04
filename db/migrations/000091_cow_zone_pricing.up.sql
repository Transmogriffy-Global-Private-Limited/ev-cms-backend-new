-- CoW Zone pricing and Roaming policy (CoW slice 8).
-- A price sheet prices one Zone for one channel: FIXED (walk-up at a parked
-- Unit) or ROAMING (a booked visit). The Zone default sheet (user_group_id
-- NULL) is the base; a customer-group override sheet replaces only the price
-- per unit for that group. Prices are immutable versions with effective_from,
-- so a change can start now or later and a later booking can pin the exact
-- version it used. A ROAMING default sheet also carries the visit fees
-- (transport + visit) and the distance slabs (km band -> minimum charge).
-- The Roaming policy is CPO-wide with an optional per-Zone override.
-- Every amount is typed in by the CPO; nothing here has a default amount.
-- Only cow_* tables are created; the existing tariffs table, its resolver and
-- the hub/charger/user-group tariff routes are untouched.

CREATE TABLE cow_zone_price_sheets (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    zone_id uuid NOT NULL,
    channel varchar(10) NOT NULL,
    user_group_id uuid,
    status varchar(10) NOT NULL,
    status_reason varchar(1000),
    version bigint NOT NULL,
    latest_price_version bigint NOT NULL,
    created_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    updated_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT uq_cow_zone_price_sheets_cpo_id_id UNIQUE (cpo_id, id),
    CONSTRAINT fk_cow_zone_price_sheets_zone FOREIGN KEY (cpo_id, zone_id)
        REFERENCES cow_zones(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_zone_price_sheets_user_group FOREIGN KEY (cpo_id, user_group_id)
        REFERENCES user_groups(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_zone_price_sheets_channel CHECK (channel IN ('FIXED', 'ROAMING')),
    CONSTRAINT chk_cow_zone_price_sheets_status CHECK (status IN ('ACTIVE', 'INACTIVE')),
    -- The Zone default sheet is always ACTIVE; only group overrides switch off.
    CONSTRAINT chk_cow_zone_price_sheets_default_active CHECK (user_group_id IS NOT NULL OR status = 'ACTIVE'),
    CONSTRAINT chk_cow_zone_price_sheets_reason CHECK (
        (status = 'ACTIVE' AND status_reason IS NULL)
        OR (status = 'INACTIVE' AND status_reason IS NOT NULL AND btrim(status_reason) <> '')
    ),
    CONSTRAINT chk_cow_zone_price_sheets_version CHECK (version > 0 AND latest_price_version > 0)
);
CREATE UNIQUE INDEX uq_cow_zone_price_sheets_default ON cow_zone_price_sheets (cpo_id, zone_id, channel) WHERE user_group_id IS NULL;
CREATE UNIQUE INDEX uq_cow_zone_price_sheets_group ON cow_zone_price_sheets (cpo_id, zone_id, channel, user_group_id) WHERE user_group_id IS NOT NULL;

-- Immutable price versions. The version in force at time T is the one with
-- the latest effective_from <= T (ties: highest price_version).
CREATE TABLE cow_zone_price_versions (
    sheet_id uuid NOT NULL,
    price_version bigint NOT NULL,
    cpo_id uuid NOT NULL,
    channel varchar(10) NOT NULL,
    is_group_override boolean NOT NULL,
    effective_from timestamptz NOT NULL,
    tariff_type varchar(10) NOT NULL,
    price_type varchar(10) NOT NULL,
    units varchar(10),
    price_per_unit numeric(12,4) NOT NULL,
    currency char(3) NOT NULL,
    transport_fee numeric(12,2),
    visit_fee numeric(12,2),
    note varchar(500),
    created_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (sheet_id, price_version),
    CONSTRAINT fk_cow_zone_price_versions_sheet FOREIGN KEY (cpo_id, sheet_id)
        REFERENCES cow_zone_price_sheets(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_zone_price_versions_version CHECK (price_version > 0),
    CONSTRAINT chk_cow_zone_price_versions_channel CHECK (channel IN ('FIXED', 'ROAMING')),
    CONSTRAINT chk_cow_zone_price_versions_tariff_type CHECK (tariff_type = 'fixed'),
    -- Same billable shapes as constants.SupportedChargingTariff.
    CONSTRAINT chk_cow_zone_price_versions_shape CHECK (
        (price_type = 'energy' AND units = 'kwh')
        OR (price_type = 'time' AND units = 'minutes')
        OR (price_type = 'sessions' AND units IS NULL)
    ),
    -- ROAMING is priced per kWh only.
    CONSTRAINT chk_cow_zone_price_versions_roaming_energy CHECK (channel <> 'ROAMING' OR price_type = 'energy'),
    CONSTRAINT chk_cow_zone_price_versions_price CHECK (price_per_unit >= 0),
    CONSTRAINT chk_cow_zone_price_versions_currency CHECK (currency = 'INR'),
    -- Visit fees belong to the ROAMING Zone default sheet only.
    CONSTRAINT chk_cow_zone_price_versions_fees CHECK (
        (channel = 'ROAMING' AND NOT is_group_override
            AND transport_fee IS NOT NULL AND transport_fee >= 0
            AND visit_fee IS NOT NULL AND visit_fee >= 0)
        OR ((channel = 'FIXED' OR is_group_override) AND transport_fee IS NULL AND visit_fee IS NULL)
    ),
    CONSTRAINT chk_cow_zone_price_versions_note CHECK (note IS NULL OR btrim(note) <> '')
);
CREATE INDEX ix_cow_zone_price_versions_effective ON cow_zone_price_versions (sheet_id, effective_from DESC, price_version DESC);

-- Distance slabs of a ROAMING default price version: straight-line km band
-- [from, to) -> minimum charge. Contiguous from 0; only the last may be open.
CREATE TABLE cow_zone_price_slabs (
    sheet_id uuid NOT NULL,
    price_version bigint NOT NULL,
    ordinal smallint NOT NULL,
    cpo_id uuid NOT NULL,
    from_meters integer NOT NULL,
    to_meters integer,
    minimum_charge numeric(12,2) NOT NULL,
    PRIMARY KEY (sheet_id, price_version, ordinal),
    CONSTRAINT fk_cow_zone_price_slabs_version FOREIGN KEY (sheet_id, price_version)
        REFERENCES cow_zone_price_versions(sheet_id, price_version) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_zone_price_slabs_ordinal CHECK (ordinal BETWEEN 1 AND 20),
    CONSTRAINT chk_cow_zone_price_slabs_band CHECK (from_meters >= 0 AND (to_meters IS NULL OR to_meters > from_meters)),
    CONSTRAINT chk_cow_zone_price_slabs_minimum CHECK (minimum_charge >= 0)
);

-- Roaming policy: zone_id NULL is the CPO-wide default (always ACTIVE); a
-- Zone row overrides it while ACTIVE. Changes apply immediately; every
-- version is kept so a booking can pin the policy it was sold under.
CREATE TABLE cow_roaming_policies (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    zone_id uuid,
    status varchar(10) NOT NULL,
    status_reason varchar(1000),
    no_show_wait_minutes integer NOT NULL,
    arrival_geofence_meters integer NOT NULL,
    safety_buffer_amount numeric(12,2) NOT NULL,
    en_route_cancel_charges_visit_fees boolean NOT NULL,
    no_show_charges_visit_fees boolean NOT NULL,
    version bigint NOT NULL,
    created_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    updated_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT uq_cow_roaming_policies_cpo_id_id UNIQUE (cpo_id, id),
    CONSTRAINT fk_cow_roaming_policies_zone FOREIGN KEY (cpo_id, zone_id)
        REFERENCES cow_zones(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_roaming_policies_status CHECK (status IN ('ACTIVE', 'INACTIVE')),
    CONSTRAINT chk_cow_roaming_policies_default_active CHECK (zone_id IS NOT NULL OR status = 'ACTIVE'),
    CONSTRAINT chk_cow_roaming_policies_reason CHECK (
        (status = 'ACTIVE' AND status_reason IS NULL)
        OR (status = 'INACTIVE' AND status_reason IS NOT NULL AND btrim(status_reason) <> '')
    ),
    CONSTRAINT chk_cow_roaming_policies_wait CHECK (no_show_wait_minutes BETWEEN 1 AND 240),
    CONSTRAINT chk_cow_roaming_policies_geofence CHECK (arrival_geofence_meters BETWEEN 25 AND 5000),
    CONSTRAINT chk_cow_roaming_policies_buffer CHECK (safety_buffer_amount >= 0),
    CONSTRAINT chk_cow_roaming_policies_version CHECK (version > 0)
);
CREATE UNIQUE INDEX uq_cow_roaming_policies_cpo_default ON cow_roaming_policies (cpo_id) WHERE zone_id IS NULL;
CREATE UNIQUE INDEX uq_cow_roaming_policies_zone ON cow_roaming_policies (cpo_id, zone_id) WHERE zone_id IS NOT NULL;

CREATE TABLE cow_roaming_policy_versions (
    policy_id uuid NOT NULL,
    version bigint NOT NULL,
    cpo_id uuid NOT NULL,
    zone_id uuid,
    change varchar(20) NOT NULL,
    status varchar(10) NOT NULL,
    status_reason varchar(1000),
    no_show_wait_minutes integer NOT NULL,
    arrival_geofence_meters integer NOT NULL,
    safety_buffer_amount numeric(12,2) NOT NULL,
    en_route_cancel_charges_visit_fees boolean NOT NULL,
    no_show_charges_visit_fees boolean NOT NULL,
    changed_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    changed_at timestamptz NOT NULL,
    PRIMARY KEY (policy_id, version),
    CONSTRAINT fk_cow_roaming_policy_versions_policy FOREIGN KEY (cpo_id, policy_id)
        REFERENCES cow_roaming_policies(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_roaming_policy_versions_change CHECK (change IN ('CREATED', 'UPDATED', 'ACTIVATED', 'DEACTIVATED')),
    CONSTRAINT chk_cow_roaming_policy_versions_status CHECK (status IN ('ACTIVE', 'INACTIVE')),
    CONSTRAINT chk_cow_roaming_policy_versions_version CHECK (version > 0)
);
