-- Removes the notice marks. The worker would then warn and remind again
-- from scratch for shifts still open.
ALTER TABLE cow_driver_duty_sessions
    DROP COLUMN IF EXISTS location_reminded_at,
    DROP COLUMN IF EXISTS charge_reminded_at,
    DROP COLUMN IF EXISTS end_warning_sent_at;
