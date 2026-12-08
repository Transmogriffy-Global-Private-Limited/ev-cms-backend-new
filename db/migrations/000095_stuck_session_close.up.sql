-- ADR 0018 rules 21 and 22: a charging session whose charger has gone silent
-- and offline is closed by CMS after the CPO's stuck-session timeout, billed
-- on the last accepted meter value. A completion that arrives after such a
-- close is billed once for any extra energy.

-- When CMS last accepted a charger fact for the session (start, meter or SoC),
-- on the CMS clock. The stuck-session check measures silence from here.
ALTER TABLE charging_sessions ADD COLUMN last_hal_fact_at timestamptz;

-- Who closed the session in CMS before the charger confirmed the end.
ALTER TABLE charging_sessions ADD COLUMN closed_by varchar(16);
ALTER TABLE charging_sessions ADD COLUMN closed_at timestamptz;
ALTER TABLE charging_sessions ADD COLUMN close_reason varchar(200);
ALTER TABLE charging_sessions ADD COLUMN closed_by_actor_id uuid;
ALTER TABLE charging_sessions ADD COLUMN close_timeout_minutes integer;

-- What the charger reported after a CMS close.
ALTER TABLE charging_sessions ADD COLUMN late_meter_stop_wh bigint;
ALTER TABLE charging_sessions ADD COLUMN late_completed_at timestamptz;
ALTER TABLE charging_sessions ADD COLUMN late_amount numeric(14,2);
ALTER TABLE charging_sessions ADD COLUMN late_status varchar(32);

ALTER TABLE charging_sessions ADD CONSTRAINT chk_charging_sessions_closed_by
    CHECK (closed_by IS NULL OR closed_by IN ('AUTO_STUCK', 'CUSTOMER', 'CPO_STAFF'));
ALTER TABLE charging_sessions ADD CONSTRAINT chk_charging_sessions_close_complete
    CHECK ((closed_by IS NULL) = (closed_at IS NULL)
       AND (closed_by IS NOT NULL OR (close_reason IS NULL AND closed_by_actor_id IS NULL AND close_timeout_minutes IS NULL)));
ALTER TABLE charging_sessions ADD CONSTRAINT chk_charging_sessions_late_status
    CHECK (late_status IS NULL OR late_status IN ('CONFIRMED_NO_EXTRA', 'BILLED', 'RECONCILIATION_REQUIRED', 'LOWER_METER'));
ALTER TABLE charging_sessions ADD CONSTRAINT chk_charging_sessions_late_after_close
    CHECK (closed_by IS NOT NULL OR (late_status IS NULL AND late_meter_stop_wh IS NULL AND late_completed_at IS NULL AND late_amount IS NULL));

-- Open sessions get their silence clock from the newest evidence already held.
UPDATE charging_sessions
   SET last_hal_fact_at = GREATEST(start_time, meter_observed_at, soc_observed_at)
 WHERE end_time IS NULL
   AND status IN ('ACTIVE', 'STOP_PENDING', 'RECONCILIATION_REQUIRED');

CREATE INDEX idx_charging_sessions_stuck_scan ON charging_sessions (last_hal_fact_at)
    WHERE end_time IS NULL AND status IN ('ACTIVE', 'STOP_PENDING', 'RECONCILIATION_REQUIRED');
CREATE INDEX idx_charging_sessions_closed_unconfirmed ON charging_sessions (closed_at)
    WHERE closed_by IS NOT NULL AND late_status IS NULL;

-- The CPO's stuck-session timeout in minutes (default 30, allowed 10 to 240).
ALTER TABLE settings ADD COLUMN stuck_session_timeout_minutes integer NOT NULL DEFAULT 30;
ALTER TABLE settings ADD CONSTRAINT chk_settings_stuck_session_timeout
    CHECK (stuck_session_timeout_minutes BETWEEN 10 AND 240);
