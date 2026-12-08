-- DOWN refuses while any session was closed by CMS: dropping the columns would
-- erase who closed it and what the charger reported afterwards.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM charging_sessions WHERE closed_by IS NOT NULL) THEN
        RAISE EXCEPTION '000095 down refused: sessions closed by CMS exist'
            USING ERRCODE = '55000';
    END IF;
END $$;

ALTER TABLE settings DROP CONSTRAINT chk_settings_stuck_session_timeout;
ALTER TABLE settings DROP COLUMN stuck_session_timeout_minutes;

DROP INDEX idx_charging_sessions_closed_unconfirmed;
DROP INDEX idx_charging_sessions_stuck_scan;

ALTER TABLE charging_sessions DROP CONSTRAINT chk_charging_sessions_late_after_close;
ALTER TABLE charging_sessions DROP CONSTRAINT chk_charging_sessions_late_status;
ALTER TABLE charging_sessions DROP CONSTRAINT chk_charging_sessions_close_complete;
ALTER TABLE charging_sessions DROP CONSTRAINT chk_charging_sessions_closed_by;

ALTER TABLE charging_sessions DROP COLUMN late_status;
ALTER TABLE charging_sessions DROP COLUMN late_amount;
ALTER TABLE charging_sessions DROP COLUMN late_completed_at;
ALTER TABLE charging_sessions DROP COLUMN late_meter_stop_wh;
ALTER TABLE charging_sessions DROP COLUMN close_timeout_minutes;
ALTER TABLE charging_sessions DROP COLUMN closed_by_actor_id;
ALTER TABLE charging_sessions DROP COLUMN close_reason;
ALTER TABLE charging_sessions DROP COLUMN closed_at;
ALTER TABLE charging_sessions DROP COLUMN closed_by;
ALTER TABLE charging_sessions DROP COLUMN last_hal_fact_at;
