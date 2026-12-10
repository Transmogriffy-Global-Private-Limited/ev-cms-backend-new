-- DOWN refuses once a Driver has changed a Unit: those rows have no staff
-- user, and the NOT NULL staff-actor rule cannot be restored over them.
-- The per-Driver toggle is dropped with its values.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cow_unit_history WHERE changed_by_driver_id IS NOT NULL)
        OR EXISTS (SELECT 1 FROM cow_units WHERE updated_by_driver_id IS NOT NULL) THEN
        RAISE EXCEPTION '000097 down refused: Driver mode switches exist'
            USING ERRCODE = '55000';
    END IF;
END $$;

ALTER TABLE cow_unit_history
    DROP CONSTRAINT chk_cow_unit_history_change,
    ADD CONSTRAINT chk_cow_unit_history_change CHECK (change IN (
        'CREATED', 'UPDATED', 'STATUS_CHANGED', 'ZONE_ASSIGNED', 'ZONE_UNASSIGNED', 'RETIRED')),
    DROP CONSTRAINT chk_cow_unit_history_driver_change,
    DROP CONSTRAINT chk_cow_unit_history_changed_by,
    DROP CONSTRAINT fk_cow_unit_history_changed_by_driver,
    ALTER COLUMN changed_by_user_id SET NOT NULL,
    DROP COLUMN changed_by_driver_id;

ALTER TABLE cow_units
    DROP CONSTRAINT chk_cow_units_updated_by,
    DROP CONSTRAINT fk_cow_units_updated_by_driver,
    ALTER COLUMN updated_by_user_id SET NOT NULL,
    DROP COLUMN updated_by_driver_id;

ALTER TABLE cow_driver_workforce
    DROP CONSTRAINT chk_cow_driver_workforce_mode_switch_change,
    DROP COLUMN mode_switch_changed_by_user_id,
    DROP COLUMN mode_switch_changed_at,
    DROP COLUMN mode_switch_allowed;
