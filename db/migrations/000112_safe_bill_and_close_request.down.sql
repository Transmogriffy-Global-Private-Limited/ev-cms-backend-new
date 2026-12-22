-- DOWN refuses once a bill was limited: dropping the columns would erase what
-- the charger reported.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM charging_sessions WHERE bill_limited_reason IS NOT NULL) THEN
        RAISE EXCEPTION '000112 down refused: charges billed on a safe reading exist'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP INDEX IF EXISTS ix_charging_sessions_cpo_bill_limited;
DROP INDEX IF EXISTS ix_charging_sessions_close_requested;
ALTER TABLE charging_sessions
    DROP CONSTRAINT IF EXISTS chk_charging_sessions_close_request,
    DROP CONSTRAINT IF EXISTS chk_charging_sessions_bill_limited,
    DROP CONSTRAINT IF EXISTS chk_charging_sessions_believable_pair,
    DROP COLUMN IF EXISTS close_request_dropped_at,
    DROP COLUMN IF EXISTS close_request_reason,
    DROP COLUMN IF EXISTS close_requested_by,
    DROP COLUMN IF EXISTS close_requested_at,
    DROP COLUMN IF EXISTS bill_limited_at,
    DROP COLUMN IF EXISTS bill_limited_reason,
    DROP COLUMN IF EXISTS reported_end_time,
    DROP COLUMN IF EXISTS reported_meter_stop_wh,
    DROP COLUMN IF EXISTS believable_meter_at,
    DROP COLUMN IF EXISTS believable_meter_wh;
