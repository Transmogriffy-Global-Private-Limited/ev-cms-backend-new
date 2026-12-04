-- CoW Fixed charging (CoW slice 11).
-- A customer can start charging on a CoW Unit's MOBILE charger while the Unit
-- stands in its Zone in FIXED mode. The charging site is then the Zone, never
-- a fake hub: price and GST come from the Zone's FIXED price sheet and GST
-- profile, frozen on the start intent like every other start.
--
-- Changes to existing tables are additive and keep every existing row valid:
--   * chargers: a MOBILE charger may be ACTIVE without a hub (it still can
--     never have a hub or be customer-visible, chk_chargers_mobile_unassigned).
--   * charging_start_intents: a site kind (HUB for every existing row), the
--     CoW Zone pricing references and a frozen service location snapshot.
--     tariff_id becomes nullable, but only a COW_ZONE intent may leave it NULL.
--   * charging_sessions: tariff_id becomes nullable, only for sessions that
--     came from a start intent (the intent says which site priced it).

ALTER TABLE chargers
    DROP CONSTRAINT chargers_active_requires_hub,
    ADD CONSTRAINT chargers_active_requires_hub
        CHECK (status <> 'ACTIVE' OR hub_id IS NOT NULL OR deployment_mode = 'MOBILE');

ALTER TABLE charging_start_intents
    ALTER COLUMN tariff_id DROP NOT NULL,
    ADD COLUMN charging_site_kind varchar(16) NOT NULL DEFAULT 'HUB',
    ADD COLUMN cow_unit_id uuid,
    ADD COLUMN cow_zone_id uuid,
    ADD COLUMN cow_zone_version bigint,
    ADD COLUMN cow_price_sheet_id uuid,
    ADD COLUMN cow_price_version bigint,
    ADD COLUMN service_location_snapshot jsonb,
    ADD CONSTRAINT chk_charging_start_intents_site_kind CHECK (charging_site_kind IN ('HUB', 'COW_ZONE')),
    ADD CONSTRAINT chk_charging_start_intents_site_shape CHECK (
        (charging_site_kind = 'HUB'
            AND tariff_id IS NOT NULL
            AND cow_unit_id IS NULL AND cow_zone_id IS NULL AND cow_zone_version IS NULL
            AND cow_price_sheet_id IS NULL AND cow_price_version IS NULL
            AND service_location_snapshot IS NULL)
        OR
        (charging_site_kind = 'COW_ZONE'
            AND tariff_id IS NULL
            AND cow_unit_id IS NOT NULL AND cow_zone_id IS NOT NULL AND cow_zone_version IS NOT NULL
            AND cow_price_sheet_id IS NOT NULL AND cow_price_version IS NOT NULL
            AND service_location_snapshot IS NOT NULL
            AND jsonb_typeof(service_location_snapshot) = 'object')
    ),
    ADD CONSTRAINT fk_charging_start_intents_cow_unit FOREIGN KEY (cpo_id, cow_unit_id)
        REFERENCES cow_units(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    ADD CONSTRAINT fk_charging_start_intents_cow_zone FOREIGN KEY (cpo_id, cow_zone_id)
        REFERENCES cow_zones(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    ADD CONSTRAINT fk_charging_start_intents_cow_price_sheet FOREIGN KEY (cpo_id, cow_price_sheet_id)
        REFERENCES cow_zone_price_sheets(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT;

CREATE INDEX ix_charging_start_intents_cow_unit ON charging_start_intents (cpo_id, cow_unit_id, created_at DESC)
    WHERE cow_unit_id IS NOT NULL;

ALTER TABLE charging_sessions
    ALTER COLUMN tariff_id DROP NOT NULL,
    ADD CONSTRAINT chk_charging_sessions_tariff_or_intent CHECK (tariff_id IS NOT NULL OR start_intent_id IS NOT NULL);
