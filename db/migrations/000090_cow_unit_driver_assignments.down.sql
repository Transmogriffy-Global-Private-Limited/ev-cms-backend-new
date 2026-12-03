-- DOWN refuses once any assignment exists: dropping the table would lose
-- Driver-to-Unit history.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cow_unit_driver_assignments) THEN
        RAISE EXCEPTION '000090 down refused: CoW Driver-to-Unit assignments exist'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP TABLE cow_unit_driver_assignments;
