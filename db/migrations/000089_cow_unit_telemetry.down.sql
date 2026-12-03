-- DOWN refuses once any reading exists: dropping the table would lose Unit
-- position and battery history.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cow_unit_telemetry) THEN
        RAISE EXCEPTION '000089 down refused: CoW Unit position or battery readings exist'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP TABLE cow_unit_telemetry;
