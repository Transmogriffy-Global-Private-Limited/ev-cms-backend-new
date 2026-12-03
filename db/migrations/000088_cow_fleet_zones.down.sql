-- DOWN refuses once any Zone, vehicle or Unit exists or any charger is
-- MOBILE: dropping them would lose fleet history.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cow_zones) OR EXISTS (SELECT 1 FROM cow_service_vehicles)
        OR EXISTS (SELECT 1 FROM cow_units) OR EXISTS (SELECT 1 FROM chargers WHERE deployment_mode <> 'FIXED') THEN
        RAISE EXCEPTION '000088 down refused: CoW Zones, vehicles, Units or MOBILE chargers exist'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP TABLE cow_unit_history;
DROP TABLE cow_units;
DROP TABLE cow_service_vehicles;
DROP TABLE cow_zone_versions;
DROP TABLE cow_zones;

ALTER TABLE chargers
    DROP CONSTRAINT chk_chargers_mobile_unassigned,
    DROP CONSTRAINT chk_chargers_deployment_mode,
    DROP COLUMN deployment_mode;
