-- CoW Unit position and battery readings (CoW slice 6).
-- One row per reading of a Unit: a position (latitude/longitude), a battery
-- level, or both. Readings are append-only; a correction is a newer reading.
-- source says who produced it: MANUAL_OPERATOR (CPO staff typing it in, the
-- only source written in this slice) or DRIVER_APP (the Driver app stream, a
-- later slice). The latest position and the latest battery of a Unit are the
-- newest readings (by observed_at) that carry them.
-- Only this table is created; no existing table changes.

CREATE TABLE cow_unit_telemetry (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    unit_id uuid NOT NULL,
    source varchar(20) NOT NULL,
    recorded_by_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    recorded_by_driver_id uuid,
    observed_at timestamptz NOT NULL,
    recorded_at timestamptz NOT NULL,
    latitude numeric(10,8),
    longitude numeric(11,8),
    accuracy_meters numeric(7,1),
    -- The ACTIVE Zone (smallest covering) the position fell in when recorded.
    zone_id uuid,
    zone_version bigint,
    battery_percent numeric(5,2),
    battery_kwh numeric(8,2),
    -- The Unit's battery capacity when the reading was recorded.
    battery_capacity_kwh numeric(8,2),
    note varchar(500),
    CONSTRAINT fk_cow_unit_telemetry_unit FOREIGN KEY (cpo_id, unit_id)
        REFERENCES cow_units(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_unit_telemetry_driver FOREIGN KEY (cpo_id, recorded_by_driver_id)
        REFERENCES cow_driver_accounts(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_unit_telemetry_zone FOREIGN KEY (cpo_id, zone_id)
        REFERENCES cow_zones(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_unit_telemetry_zone_version FOREIGN KEY (zone_id, zone_version)
        REFERENCES cow_zone_versions(zone_id, version) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_unit_telemetry_source CHECK (
        (source = 'MANUAL_OPERATOR' AND recorded_by_user_id IS NOT NULL AND recorded_by_driver_id IS NULL)
        OR (source = 'DRIVER_APP' AND recorded_by_driver_id IS NOT NULL AND recorded_by_user_id IS NULL)
    ),
    CONSTRAINT chk_cow_unit_telemetry_not_empty CHECK (latitude IS NOT NULL OR battery_percent IS NOT NULL),
    CONSTRAINT chk_cow_unit_telemetry_position CHECK (
        (latitude IS NULL AND longitude IS NULL AND accuracy_meters IS NULL AND zone_id IS NULL)
        OR (latitude IS NOT NULL AND longitude IS NOT NULL
            AND latitude BETWEEN -90 AND 90 AND longitude BETWEEN -180 AND 180
            AND NOT (latitude = 0 AND longitude = 0))
    ),
    CONSTRAINT chk_cow_unit_telemetry_accuracy CHECK (accuracy_meters IS NULL OR (accuracy_meters > 0 AND accuracy_meters <= 100000)),
    CONSTRAINT chk_cow_unit_telemetry_zone CHECK ((zone_id IS NULL) = (zone_version IS NULL)),
    CONSTRAINT chk_cow_unit_telemetry_battery CHECK (
        (battery_percent IS NULL AND battery_kwh IS NULL AND battery_capacity_kwh IS NULL)
        OR (battery_percent IS NOT NULL AND battery_kwh IS NOT NULL AND battery_capacity_kwh IS NOT NULL
            AND battery_percent BETWEEN 0 AND 100 AND battery_capacity_kwh > 0
            AND battery_kwh >= 0 AND battery_kwh <= battery_capacity_kwh)
    ),
    CONSTRAINT chk_cow_unit_telemetry_observed CHECK (observed_at <= recorded_at + interval '2 minutes'),
    CONSTRAINT chk_cow_unit_telemetry_note CHECK (note IS NULL OR btrim(note) <> '')
);
-- History of one Unit, newest first.
CREATE INDEX ix_cow_unit_telemetry_unit ON cow_unit_telemetry (cpo_id, unit_id, observed_at DESC, id DESC);
-- Latest position / latest battery of a Unit.
CREATE INDEX ix_cow_unit_telemetry_unit_position ON cow_unit_telemetry (cpo_id, unit_id, observed_at DESC, id DESC)
    WHERE latitude IS NOT NULL;
CREATE INDEX ix_cow_unit_telemetry_unit_battery ON cow_unit_telemetry (cpo_id, unit_id, observed_at DESC, id DESC)
    WHERE battery_percent IS NOT NULL;
