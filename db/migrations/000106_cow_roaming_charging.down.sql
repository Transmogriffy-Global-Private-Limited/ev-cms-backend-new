-- DOWN refuses once a Driver stop reason was recorded: dropping it would lose
-- why the minimum was or was not billed.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cow_roaming_bookings WHERE stop_reason IS NOT NULL) THEN
        RAISE EXCEPTION '000106 down refused: a Driver stop reason was recorded'
            USING ERRCODE = '55000';
    END IF;
END $$;

ALTER TABLE cow_roaming_bookings
    DROP CONSTRAINT chk_cow_roaming_bookings_stop_note,
    DROP CONSTRAINT chk_cow_roaming_bookings_stop_reason,
    DROP COLUMN stop_note,
    DROP COLUMN stop_reason;
