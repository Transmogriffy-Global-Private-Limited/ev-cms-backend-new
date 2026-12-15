-- Removes the stop acceptance record. Sessions already billed up to an
-- accepted meter keep their stored amounts; open sessions lose the limit.
ALTER TABLE charging_sessions
    DROP CONSTRAINT IF EXISTS chk_charging_sessions_stop_ignored_needs_acceptance,
    DROP CONSTRAINT IF EXISTS chk_charging_sessions_stop_accepted_meter,
    DROP CONSTRAINT IF EXISTS chk_charging_sessions_stop_accepted_pair,
    DROP COLUMN IF EXISTS meter_changed_at,
    DROP COLUMN IF EXISTS stop_ignored_at,
    DROP COLUMN IF EXISTS stop_accepted_meter_wh,
    DROP COLUMN IF EXISTS stop_accepted_at;
