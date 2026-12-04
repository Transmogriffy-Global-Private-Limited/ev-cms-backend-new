-- DOWN refuses once CoW Fixed charging was used or a MOBILE charger is ACTIVE:
-- restoring NOT NULL tariff_id and the hub-only ACTIVE rule would fail on, or
-- silently misdescribe, those rows.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM charging_start_intents WHERE charging_site_kind <> 'HUB')
        OR EXISTS (SELECT 1 FROM charging_sessions WHERE tariff_id IS NULL)
        OR EXISTS (SELECT 1 FROM chargers WHERE status = 'ACTIVE' AND hub_id IS NULL) THEN
        RAISE EXCEPTION '000093 down refused: CoW Fixed charging intents/sessions or ACTIVE hubless chargers exist'
            USING ERRCODE = '55000';
    END IF;
END $$;

ALTER TABLE charging_sessions
    DROP CONSTRAINT chk_charging_sessions_tariff_or_intent,
    ALTER COLUMN tariff_id SET NOT NULL;

DROP INDEX ix_charging_start_intents_cow_unit;

ALTER TABLE charging_start_intents
    DROP CONSTRAINT fk_charging_start_intents_cow_price_sheet,
    DROP CONSTRAINT fk_charging_start_intents_cow_zone,
    DROP CONSTRAINT fk_charging_start_intents_cow_unit,
    DROP CONSTRAINT chk_charging_start_intents_site_shape,
    DROP CONSTRAINT chk_charging_start_intents_site_kind,
    DROP COLUMN service_location_snapshot,
    DROP COLUMN cow_price_version,
    DROP COLUMN cow_price_sheet_id,
    DROP COLUMN cow_zone_version,
    DROP COLUMN cow_zone_id,
    DROP COLUMN cow_unit_id,
    DROP COLUMN charging_site_kind,
    ALTER COLUMN tariff_id SET NOT NULL;

ALTER TABLE chargers
    DROP CONSTRAINT chargers_active_requires_hub,
    ADD CONSTRAINT chargers_active_requires_hub
        CHECK (status <> 'ACTIVE' OR hub_id IS NOT NULL);
