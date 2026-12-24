ALTER TABLE cow_roaming_booking_vans
    DROP COLUMN IF EXISTS charger_offline_told_since;

DROP INDEX IF EXISTS ix_wallet_recharge_orders_next_check;
ALTER TABLE wallet_recharge_orders
    DROP CONSTRAINT IF EXISTS chk_wallet_recharge_orders_check_open,
    DROP CONSTRAINT IF EXISTS chk_wallet_recharge_orders_office_reason,
    DROP COLUMN IF EXISTS office_reason,
    DROP COLUMN IF EXISTS check_count,
    DROP COLUMN IF EXISTS next_check_at;
