-- CoW fleet and Zones (CoW slice 5).
-- A Zone is a CPO-drawn circle (center + radius) with its own GST profile. A
-- service vehicle is a van. A Unit is one van + one mobile charger + battery
-- capacity, optionally assigned to one Zone in FIXED or ROAMING mode. A
-- charger put into a live Unit becomes MOBILE: it can never have a hub or be
-- customer-visible while MOBILE, so the existing hub-based charging start
-- path cannot reach it. The charger stays an ordinary OCPP charger for the
-- HAL; nothing HAL-facing changes.
-- Only cow_* tables are created; on existing tables only chargers gains the
-- deployment_mode column (default FIXED) and one CHECK.

ALTER TABLE chargers
    ADD COLUMN deployment_mode varchar(10) NOT NULL DEFAULT 'FIXED',
    ADD CONSTRAINT chk_chargers_deployment_mode CHECK (deployment_mode IN ('FIXED', 'MOBILE')),
    ADD CONSTRAINT chk_chargers_mobile_unassigned CHECK (
        deployment_mode = 'FIXED' OR (hub_id IS NULL AND NOT customer_visibility)
    );

CREATE TABLE cow_zones (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    name varchar(120) NOT NULL,
    center_latitude numeric(10,8) NOT NULL,
    center_longitude numeric(11,8) NOT NULL,
    radius_meters integer NOT NULL,
    state varchar(100) NOT NULL,
    gst_id uuid NOT NULL,
    status varchar(10) NOT NULL,
    status_reason varchar(1000),
    version bigint NOT NULL,
    created_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    updated_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT uq_cow_zones_cpo_id_id UNIQUE (cpo_id, id),
    CONSTRAINT fk_cow_zones_gst FOREIGN KEY (cpo_id, gst_id)
        REFERENCES gsts(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_zones_name CHECK (btrim(name) <> '' AND name = btrim(name)),
    CONSTRAINT chk_cow_zones_latitude CHECK (center_latitude BETWEEN -90 AND 90),
    CONSTRAINT chk_cow_zones_longitude CHECK (center_longitude BETWEEN -180 AND 180),
    CONSTRAINT chk_cow_zones_radius CHECK (radius_meters BETWEEN 100 AND 200000),
    CONSTRAINT chk_cow_zones_state CHECK (btrim(state) <> ''),
    CONSTRAINT chk_cow_zones_status CHECK (status IN ('ACTIVE', 'INACTIVE')),
    CONSTRAINT chk_cow_zones_status_reason CHECK (status_reason IS NULL OR btrim(status_reason) <> ''),
    CONSTRAINT chk_cow_zones_version CHECK (version > 0)
);
CREATE UNIQUE INDEX uq_cow_zones_cpo_name ON cow_zones (cpo_id, lower(name));
-- Two Zones with the same center and radius would be ambiguous.
CREATE UNIQUE INDEX uq_cow_zones_cpo_circle ON cow_zones (cpo_id, center_latitude, center_longitude, radius_meters);
CREATE INDEX ix_cow_zones_cpo_updated ON cow_zones (cpo_id, updated_at DESC, id DESC);
CREATE INDEX ix_cow_zones_cpo_active ON cow_zones (cpo_id) WHERE status = 'ACTIVE';

-- Every version of every Zone, so later bookings can point at the exact Zone
-- version they used.
CREATE TABLE cow_zone_versions (
    zone_id uuid NOT NULL,
    version bigint NOT NULL,
    cpo_id uuid NOT NULL,
    change varchar(20) NOT NULL,
    name varchar(120) NOT NULL,
    center_latitude numeric(10,8) NOT NULL,
    center_longitude numeric(11,8) NOT NULL,
    radius_meters integer NOT NULL,
    state varchar(100) NOT NULL,
    gst_id uuid NOT NULL,
    status varchar(10) NOT NULL,
    status_reason varchar(1000),
    changed_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    changed_at timestamptz NOT NULL,
    PRIMARY KEY (zone_id, version),
    CONSTRAINT fk_cow_zone_versions_zone FOREIGN KEY (cpo_id, zone_id)
        REFERENCES cow_zones(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_zone_versions_change CHECK (change IN ('CREATED', 'UPDATED', 'ACTIVATED', 'DEACTIVATED')),
    CONSTRAINT chk_cow_zone_versions_status CHECK (status IN ('ACTIVE', 'INACTIVE')),
    CONSTRAINT chk_cow_zone_versions_version CHECK (version > 0)
);

CREATE TABLE cow_service_vehicles (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    registration_number varchar(12) NOT NULL,
    make varchar(100) NOT NULL,
    model varchar(100) NOT NULL,
    insurance_valid_until date,
    fitness_valid_until date,
    status varchar(12) NOT NULL,
    status_reason varchar(1000),
    version bigint NOT NULL,
    created_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    updated_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    retired_at timestamptz,
    CONSTRAINT uq_cow_service_vehicles_cpo_id_id UNIQUE (cpo_id, id),
    CONSTRAINT chk_cow_service_vehicles_registration CHECK (registration_number ~ '^[A-Z0-9]{6,12}$'),
    CONSTRAINT chk_cow_service_vehicles_make CHECK (btrim(make) <> ''),
    CONSTRAINT chk_cow_service_vehicles_model CHECK (btrim(model) <> ''),
    CONSTRAINT chk_cow_service_vehicles_status CHECK (status IN ('ACTIVE', 'MAINTENANCE', 'RETIRED')),
    CONSTRAINT chk_cow_service_vehicles_retired CHECK ((status = 'RETIRED') = (retired_at IS NOT NULL)),
    CONSTRAINT chk_cow_service_vehicles_reason CHECK (
        (status = 'ACTIVE' AND status_reason IS NULL)
        OR (status <> 'ACTIVE' AND status_reason IS NOT NULL AND btrim(status_reason) <> '')
    ),
    CONSTRAINT chk_cow_service_vehicles_version CHECK (version > 0)
);
-- A retired van frees its registration number for a new record.
CREATE UNIQUE INDEX uq_cow_service_vehicles_registration ON cow_service_vehicles (cpo_id, registration_number) WHERE status <> 'RETIRED';
CREATE INDEX ix_cow_service_vehicles_cpo_updated ON cow_service_vehicles (cpo_id, updated_at DESC, id DESC);

CREATE TABLE cow_units (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    code varchar(40) NOT NULL,
    vehicle_id uuid NOT NULL,
    charger_id uuid NOT NULL,
    battery_capacity_kwh numeric(8,2) NOT NULL,
    status varchar(12) NOT NULL,
    status_reason varchar(1000),
    zone_id uuid,
    operating_mode varchar(10),
    zone_assigned_at timestamptz,
    zone_assigned_by_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    version bigint NOT NULL,
    created_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    updated_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    retired_at timestamptz,
    CONSTRAINT uq_cow_units_cpo_id_id UNIQUE (cpo_id, id),
    CONSTRAINT fk_cow_units_vehicle FOREIGN KEY (cpo_id, vehicle_id)
        REFERENCES cow_service_vehicles(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_units_charger FOREIGN KEY (cpo_id, charger_id)
        REFERENCES chargers(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_units_zone FOREIGN KEY (cpo_id, zone_id)
        REFERENCES cow_zones(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_units_code CHECK (code ~ '^[A-Z0-9][A-Z0-9-]{0,39}$'),
    CONSTRAINT chk_cow_units_battery CHECK (battery_capacity_kwh > 0 AND battery_capacity_kwh <= 2000),
    CONSTRAINT chk_cow_units_status CHECK (status IN ('ACTIVE', 'MAINTENANCE', 'RETIRED')),
    CONSTRAINT chk_cow_units_retired CHECK ((status = 'RETIRED') = (retired_at IS NOT NULL)),
    CONSTRAINT chk_cow_units_reason CHECK (
        (status = 'ACTIVE' AND status_reason IS NULL)
        OR (status <> 'ACTIVE' AND status_reason IS NOT NULL AND btrim(status_reason) <> '')
    ),
    CONSTRAINT chk_cow_units_mode CHECK (operating_mode IS NULL OR operating_mode IN ('FIXED', 'ROAMING')),
    CONSTRAINT chk_cow_units_zone_assignment CHECK (
        (zone_id IS NULL AND operating_mode IS NULL AND zone_assigned_at IS NULL AND zone_assigned_by_user_id IS NULL)
        OR (zone_id IS NOT NULL AND operating_mode IS NOT NULL AND zone_assigned_at IS NOT NULL AND zone_assigned_by_user_id IS NOT NULL)
    ),
    CONSTRAINT chk_cow_units_retired_unassigned CHECK (status <> 'RETIRED' OR zone_id IS NULL),
    CONSTRAINT chk_cow_units_version CHECK (version > 0)
);
-- A van, a charger and a code belong to at most one live (not RETIRED) Unit.
CREATE UNIQUE INDEX uq_cow_units_live_vehicle ON cow_units (cpo_id, vehicle_id) WHERE status <> 'RETIRED';
CREATE UNIQUE INDEX uq_cow_units_live_charger ON cow_units (cpo_id, charger_id) WHERE status <> 'RETIRED';
CREATE UNIQUE INDEX uq_cow_units_live_code ON cow_units (cpo_id, code) WHERE status <> 'RETIRED';
CREATE INDEX ix_cow_units_cpo_updated ON cow_units (cpo_id, updated_at DESC, id DESC);
CREATE INDEX ix_cow_units_zone ON cow_units (cpo_id, zone_id) WHERE zone_id IS NOT NULL;

-- Every version of every Unit (pairing, battery, status and Zone history).
CREATE TABLE cow_unit_history (
    unit_id uuid NOT NULL,
    version bigint NOT NULL,
    cpo_id uuid NOT NULL,
    change varchar(20) NOT NULL,
    code varchar(40) NOT NULL,
    vehicle_id uuid NOT NULL,
    charger_id uuid NOT NULL,
    battery_capacity_kwh numeric(8,2) NOT NULL,
    status varchar(12) NOT NULL,
    zone_id uuid,
    operating_mode varchar(10),
    reason varchar(1000),
    changed_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    changed_at timestamptz NOT NULL,
    PRIMARY KEY (unit_id, version),
    CONSTRAINT fk_cow_unit_history_unit FOREIGN KEY (cpo_id, unit_id)
        REFERENCES cow_units(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_unit_history_change CHECK (change IN (
        'CREATED', 'UPDATED', 'STATUS_CHANGED', 'ZONE_ASSIGNED', 'ZONE_UNASSIGNED', 'RETIRED')),
    CONSTRAINT chk_cow_unit_history_version CHECK (version > 0)
);
