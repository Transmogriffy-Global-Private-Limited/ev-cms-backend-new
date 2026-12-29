-- Newest charger connection wins: the HAL now closes the older connection when
-- the same charger connects again, and says so on the connection it let in.
-- Earlier rows were never a replacement, so the default is right for them.
ALTER TABLE charger_connection_history
    ADD COLUMN replaced_open_connection boolean NOT NULL DEFAULT false;

CREATE INDEX ix_charger_connection_history_replaced
    ON charger_connection_history (cpo_id, observed_at, id)
    WHERE replaced_open_connection;

-- The limits of the office alerts a CPO may change or turn off. A CPO without
-- a row uses the defaults in src/cpoanalytics/alert_settings.go. The limits
-- only decide what the office is shown; they never block a charger.
CREATE TABLE cpo_alert_settings (
    cpo_id uuid PRIMARY KEY REFERENCES cpos(id) ON DELETE CASCADE,
    charger_switching_enabled boolean NOT NULL,
    charger_switching_count integer NOT NULL,
    charger_switching_within_minutes integer NOT NULL,
    charger_offline_enabled boolean NOT NULL,
    charger_offline_after_minutes integer NOT NULL,
    connector_fault_enabled boolean NOT NULL,
    connector_fault_after_minutes integer NOT NULL,
    failed_starts_enabled boolean NOT NULL,
    failed_starts_count integer NOT NULL,
    failed_starts_within_hours integer NOT NULL,
    dispute_waiting_enabled boolean NOT NULL,
    dispute_waiting_after_hours integer NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT chk_cpo_alert_settings_limits CHECK (
        charger_switching_count BETWEEN 2 AND 20
        AND charger_switching_within_minutes BETWEEN 5 AND 60
        AND charger_offline_after_minutes BETWEEN 5 AND 240
        AND connector_fault_after_minutes BETWEEN 5 AND 240
        AND failed_starts_count BETWEEN 2 AND 20
        AND failed_starts_within_hours BETWEEN 1 AND 72
        AND dispute_waiting_after_hours BETWEEN 1 AND 168)
);
