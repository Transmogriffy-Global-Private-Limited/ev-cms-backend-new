-- CoW Driver mode switch (ADR 0018 rule 3).
-- 1. A per-Driver toggle on the roster row, set by CPO staff. ON by default
--    (owner, 2026-12-08), so every existing and new Driver starts allowed.
--    The changed-at/by pair stays NULL until staff first change it.
-- 2. A Driver can be the actor of a Unit change: cow_units and
--    cow_unit_history gain a Driver id beside the staff user id, and exactly
--    one of the two is set on every row. Staff writes keep filling the user id.
-- 3. A Driver switch writes the history change MODE_CHANGED.
-- Adding a column with a constant default does not rewrite the table.

ALTER TABLE cow_driver_workforce
    ADD COLUMN mode_switch_allowed boolean NOT NULL DEFAULT true,
    ADD COLUMN mode_switch_changed_at timestamptz,
    ADD COLUMN mode_switch_changed_by_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    ADD CONSTRAINT chk_cow_driver_workforce_mode_switch_change CHECK (
        (mode_switch_changed_at IS NULL) = (mode_switch_changed_by_user_id IS NULL));

ALTER TABLE cow_units
    ADD COLUMN updated_by_driver_id uuid,
    ALTER COLUMN updated_by_user_id DROP NOT NULL,
    ADD CONSTRAINT fk_cow_units_updated_by_driver FOREIGN KEY (cpo_id, updated_by_driver_id)
        REFERENCES cow_driver_accounts(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    ADD CONSTRAINT chk_cow_units_updated_by CHECK (
        (updated_by_user_id IS NULL) <> (updated_by_driver_id IS NULL));

ALTER TABLE cow_unit_history
    ADD COLUMN changed_by_driver_id uuid,
    ALTER COLUMN changed_by_user_id DROP NOT NULL,
    ADD CONSTRAINT fk_cow_unit_history_changed_by_driver FOREIGN KEY (cpo_id, changed_by_driver_id)
        REFERENCES cow_driver_accounts(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    ADD CONSTRAINT chk_cow_unit_history_changed_by CHECK (
        (changed_by_user_id IS NULL) <> (changed_by_driver_id IS NULL)),
    -- MODE_CHANGED is written only by a Driver switch.
    ADD CONSTRAINT chk_cow_unit_history_driver_change CHECK (
        (change = 'MODE_CHANGED') = (changed_by_driver_id IS NOT NULL)),
    DROP CONSTRAINT chk_cow_unit_history_change,
    ADD CONSTRAINT chk_cow_unit_history_change CHECK (change IN (
        'CREATED', 'UPDATED', 'STATUS_CHANGED', 'ZONE_ASSIGNED', 'ZONE_UNASSIGNED', 'RETIRED', 'MODE_CHANGED'));
