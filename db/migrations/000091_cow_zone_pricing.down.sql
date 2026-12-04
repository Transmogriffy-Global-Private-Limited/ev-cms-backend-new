-- DOWN refuses once any price sheet or Roaming policy exists: dropping the
-- tables would lose the CPO's typed-in prices and their history.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cow_zone_price_sheets) OR EXISTS (SELECT 1 FROM cow_roaming_policies) THEN
        RAISE EXCEPTION '000091 down refused: CoW Zone price sheets or Roaming policies exist'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP TABLE cow_roaming_policy_versions;
DROP TABLE cow_roaming_policies;
DROP TABLE cow_zone_price_slabs;
DROP TABLE cow_zone_price_versions;
DROP TABLE cow_zone_price_sheets;
