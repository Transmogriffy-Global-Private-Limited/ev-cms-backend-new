-- DOWN refuses while any booking has several live van rows: the
-- one-live-row-per-booking index could not be rebuilt over them.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cow_roaming_booking_vans
               WHERE state IN ('OFFERED', 'ACCEPTED')
               GROUP BY cpo_id, booking_id HAVING count(*) > 1) THEN
        RAISE EXCEPTION '000104 down refused: a booking has several live van rows'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP TABLE cow_roaming_booking_requests;
ALTER TABLE cow_roaming_settings
    DROP CONSTRAINT chk_cow_roaming_settings_multi_offer,
    DROP COLUMN multi_offer_max_vans;
ALTER TABLE cow_roaming_bookings
    DROP CONSTRAINT chk_cow_roaming_bookings_code_attempts,
    DROP CONSTRAINT chk_cow_roaming_bookings_code,
    DROP CONSTRAINT chk_cow_roaming_bookings_last_outcome,
    DROP COLUMN code_locked_until,
    DROP COLUMN code_failed_attempts,
    DROP COLUMN code_key_id,
    DROP COLUMN code_ciphertext,
    DROP COLUMN last_outcome;
DROP INDEX ix_cow_roaming_booking_vans_offered;
DROP INDEX uq_cow_roaming_booking_vans_accepted_booking;
CREATE UNIQUE INDEX uq_cow_roaming_booking_vans_live_booking ON cow_roaming_booking_vans (cpo_id, booking_id) WHERE state IN ('OFFERED', 'ACCEPTED');
