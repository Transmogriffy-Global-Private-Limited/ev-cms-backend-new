-- Charger usage scope (CoW slice 11a).
-- Some chargers are built for CoW vans and must never serve a hub; some hub
-- chargers must never be put in a van. The CPO tags each charger when it is
-- registered (and may change the tag later while it still fits):
--   ANY       hub or CoW Unit (every existing charger; behaviour unchanged)
--   HUB_ONLY  never paired into a CoW Unit (never MOBILE)
--   COW_ONLY  never on a hub and never shown in the customer network
-- Only chargers changes: one column with a default and two CHECKs that every
-- existing row already satisfies (every existing row becomes ANY).

ALTER TABLE chargers
    ADD COLUMN usage_scope varchar(10) NOT NULL DEFAULT 'ANY',
    ADD CONSTRAINT chk_chargers_usage_scope CHECK (usage_scope IN ('ANY', 'HUB_ONLY', 'COW_ONLY')),
    ADD CONSTRAINT chk_chargers_usage_scope_hub_only CHECK (
        usage_scope <> 'HUB_ONLY' OR deployment_mode = 'FIXED'
    ),
    ADD CONSTRAINT chk_chargers_usage_scope_cow_only CHECK (
        usage_scope <> 'COW_ONLY' OR (hub_id IS NULL AND NOT customer_visibility)
    );

CREATE INDEX ix_chargers_cpo_usage_scope ON chargers (cpo_id, usage_scope) WHERE usage_scope <> 'ANY';
