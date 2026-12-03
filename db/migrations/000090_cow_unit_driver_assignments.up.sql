-- CoW Driver-to-Unit assignment (CoW slice 7).
-- CPO staff put one Driver on one Unit. A live assignment has ended_at NULL;
-- ending it (staff unassign, Unit retired, Driver suspended) fills ended_at,
-- the actor and end_reason, so every assignment stays as history.
-- At most one live assignment per Unit and per Driver.
-- Only this table is created; no existing table changes.

CREATE TABLE cow_unit_driver_assignments (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    unit_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    assigned_at timestamptz NOT NULL,
    assigned_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    note varchar(500),
    ended_at timestamptz,
    ended_by_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    end_reason varchar(20),
    end_note varchar(1000),
    CONSTRAINT fk_cow_unit_driver_assignments_unit FOREIGN KEY (cpo_id, unit_id)
        REFERENCES cow_units(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    -- A Driver can be assigned only once on the CPO's roster.
    CONSTRAINT fk_cow_unit_driver_assignments_driver FOREIGN KEY (cpo_id, driver_id)
        REFERENCES cow_driver_workforce(cpo_id, driver_id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_unit_driver_assignments_note CHECK (note IS NULL OR btrim(note) <> ''),
    -- Live, or ended with a reason. UNASSIGNED always has the staff user who did it.
    CONSTRAINT chk_cow_unit_driver_assignments_end CHECK (
        (ended_at IS NULL AND ended_by_user_id IS NULL AND end_reason IS NULL AND end_note IS NULL)
        OR (ended_at IS NOT NULL AND ended_at >= assigned_at
            AND end_reason IN ('UNASSIGNED', 'UNIT_RETIRED', 'DRIVER_SUSPENDED')
            AND (end_reason <> 'UNASSIGNED' OR ended_by_user_id IS NOT NULL)
            AND (end_note IS NULL OR btrim(end_note) <> ''))
    )
);
CREATE UNIQUE INDEX uq_cow_unit_driver_assignments_live_unit ON cow_unit_driver_assignments (cpo_id, unit_id) WHERE ended_at IS NULL;
CREATE UNIQUE INDEX uq_cow_unit_driver_assignments_live_driver ON cow_unit_driver_assignments (cpo_id, driver_id) WHERE ended_at IS NULL;
CREATE INDEX ix_cow_unit_driver_assignments_unit ON cow_unit_driver_assignments (cpo_id, unit_id, assigned_at DESC, id DESC);
CREATE INDEX ix_cow_unit_driver_assignments_driver ON cow_unit_driver_assignments (cpo_id, driver_id, assigned_at DESC, id DESC);
