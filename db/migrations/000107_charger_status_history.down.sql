-- DOWN refuses once any status change was recorded: the history cannot be
-- rebuilt, so dropping it would lose uptime data for good.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM charger_connection_history) OR EXISTS (SELECT 1 FROM connector_status_history) THEN
        RAISE EXCEPTION '000107 down refused: charger status history was recorded'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP TABLE connector_status_history;
DROP TABLE charger_connection_history;
