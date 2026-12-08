-- CoW FIXED spot (slice 11b): where a FIXED van stands, as a point and a
-- label, set by its Driver on duty or by CPO staff (office). Display only:
-- the FIXED start gate never reads it.
-- Rows are append-only. A SET row holds the spot and the context it was set
-- in (duty shift, Driver assignment, Unit version, Zone and Zone version); a
-- CLEAR row ends it. The current spot of a Unit is its newest row when that
-- row is a SET that is still valid: the application checks on every read
-- that the duty shift is still open, the assignment still live, the Unit
-- stayed ACTIVE in the same Zone in FIXED mode since that version, and the
-- point is still inside the Zone circle. So a spot ends with the shift, an
-- unassign, a Zone or mode change, MAINTENANCE or retire without a write.
-- A Driver SET also stored a Driver GPS reading at the point (reading_id).
-- Only this table is created; no existing table changes.

CREATE TABLE cow_unit_fixed_spots (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    unit_id uuid NOT NULL,
    action varchar(5) NOT NULL,
    actor varchar(6) NOT NULL,
    driver_id uuid,
    user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    reason varchar(1000),
    duty_session_id uuid REFERENCES cow_driver_duty_sessions(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    assignment_id uuid REFERENCES cow_unit_driver_assignments(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    unit_version bigint,
    zone_id uuid,
    zone_version bigint,
    latitude numeric(10,8),
    longitude numeric(11,8),
    accuracy_meters numeric(7,1),
    label varchar(80),
    reading_id uuid REFERENCES cow_unit_telemetry(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    created_at timestamptz NOT NULL,
    CONSTRAINT fk_cow_unit_fixed_spots_unit FOREIGN KEY (cpo_id, unit_id)
        REFERENCES cow_units(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_unit_fixed_spots_driver FOREIGN KEY (cpo_id, driver_id)
        REFERENCES cow_driver_accounts(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_unit_fixed_spots_zone FOREIGN KEY (cpo_id, zone_id)
        REFERENCES cow_zones(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_unit_fixed_spots_zone_version FOREIGN KEY (zone_id, zone_version)
        REFERENCES cow_zone_versions(zone_id, version) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_unit_fixed_spots_action CHECK (action IN ('SET', 'CLEAR')),
    -- DRIVER rows name the Driver; OFFICE rows name the staff user and need a reason.
    CONSTRAINT chk_cow_unit_fixed_spots_actor CHECK (
        (actor = 'DRIVER' AND driver_id IS NOT NULL AND user_id IS NULL AND reason IS NULL)
        OR (actor = 'OFFICE' AND user_id IS NOT NULL AND driver_id IS NULL AND reason IS NOT NULL)
    ),
    CONSTRAINT chk_cow_unit_fixed_spots_reason CHECK (reason IS NULL OR char_length(btrim(reason)) >= 3),
    CONSTRAINT chk_cow_unit_fixed_spots_shape CHECK (
        (action = 'SET'
            AND duty_session_id IS NOT NULL AND assignment_id IS NOT NULL AND unit_version > 0
            AND zone_id IS NOT NULL AND zone_version IS NOT NULL
            AND latitude IS NOT NULL AND longitude IS NOT NULL
            AND latitude BETWEEN -90 AND 90 AND longitude BETWEEN -180 AND 180
            AND NOT (latitude = 0 AND longitude = 0)
            AND label IS NOT NULL AND char_length(btrim(label)) BETWEEN 3 AND 80
            AND ((actor = 'DRIVER') = (reading_id IS NOT NULL)))
        OR (action = 'CLEAR'
            AND duty_session_id IS NULL AND assignment_id IS NULL AND unit_version IS NULL
            AND zone_id IS NULL AND zone_version IS NULL AND latitude IS NULL AND longitude IS NULL
            AND accuracy_meters IS NULL AND label IS NULL AND reading_id IS NULL)
    ),
    CONSTRAINT chk_cow_unit_fixed_spots_accuracy CHECK (accuracy_meters IS NULL OR (accuracy_meters > 0 AND accuracy_meters <= 100000))
);
-- Newest row of a Unit (the current spot), and a Unit's spot history.
CREATE INDEX ix_cow_unit_fixed_spots_unit ON cow_unit_fixed_spots (cpo_id, unit_id, created_at DESC, id DESC);
