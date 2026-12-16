-- DOWN refuses once a booking or a ROAMING settings row exists: their money
-- trail (holds, frozen quotes) and the CPO's settings would be lost.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cow_roaming_bookings)
        OR EXISTS (SELECT 1 FROM cow_roaming_settings) THEN
        RAISE EXCEPTION '000103 down refused: ROAMING bookings or settings exist'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP INDEX ix_charging_sessions_roaming_booking;
ALTER TABLE charging_sessions
    DROP CONSTRAINT fk_charging_sessions_roaming_booking,
    DROP COLUMN roaming_booking_id;
DROP INDEX ix_charging_start_intents_roaming_booking;
ALTER TABLE charging_start_intents
    DROP CONSTRAINT fk_charging_start_intents_roaming_booking,
    DROP COLUMN roaming_booking_id;

DROP TABLE cow_roaming_booking_hold_changes;
DROP TABLE cow_roaming_booking_holds;
DROP TABLE cow_roaming_booking_vans;
DROP TABLE cow_roaming_bookings;
DROP TABLE cow_roaming_setting_versions;
DROP TABLE cow_roaming_settings;
