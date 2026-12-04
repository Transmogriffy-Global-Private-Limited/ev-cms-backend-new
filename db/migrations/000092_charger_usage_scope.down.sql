-- DOWN refuses once any charger is tagged HUB_ONLY or COW_ONLY: dropping the
-- column would silently lose the CPO's tags and let a CoW-only charger onto a
-- hub (or a hub-only charger into a van).
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM chargers WHERE usage_scope <> 'ANY') THEN
        RAISE EXCEPTION '000092 down refused: chargers tagged HUB_ONLY or COW_ONLY exist'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP INDEX ix_chargers_cpo_usage_scope;

ALTER TABLE chargers
    DROP CONSTRAINT chk_chargers_usage_scope_cow_only,
    DROP CONSTRAINT chk_chargers_usage_scope_hub_only,
    DROP CONSTRAINT chk_chargers_usage_scope,
    DROP COLUMN usage_scope;
