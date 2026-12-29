DROP TABLE IF EXISTS cpo_alert_settings;
DROP INDEX IF EXISTS ix_charger_connection_history_replaced;
ALTER TABLE charger_connection_history
    DROP COLUMN IF EXISTS replaced_open_connection;
