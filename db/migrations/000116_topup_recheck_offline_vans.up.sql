-- Top-up re-check: the backend asks Razorpay again about top-ups the app never
-- confirmed. next_check_at is the next time to ask (NULL: nothing left to
-- ask), check_count how often it asked. office_reason says why money that was
-- paid was not added to the wallet by itself. A PAID order may keep a
-- next_check_at: the release before this one, put back after a failed deploy,
-- does not know the column. The re-check only looks at PAYMENT_PENDING orders.
ALTER TABLE wallet_recharge_orders
    ADD COLUMN next_check_at timestamptz,
    ADD COLUMN check_count integer NOT NULL DEFAULT 0,
    ADD COLUMN office_reason varchar(30),
    ADD CONSTRAINT chk_wallet_recharge_orders_office_reason CHECK (office_reason IN (
        'REFUNDED', 'PARTLY_REFUNDED', 'AMOUNT_MISMATCH', 'ACCOUNT_DELETED', 'OFFICE_CREDITED', 'NOT_CHECKED')),
    ADD CONSTRAINT chk_wallet_recharge_orders_check_open CHECK (
        next_check_at IS NULL OR (office_reason IS NULL AND provider_order_id IS NOT NULL));

CREATE INDEX ix_wallet_recharge_orders_next_check
    ON wallet_recharge_orders (next_check_at)
    WHERE next_check_at IS NOT NULL;

-- Unfinished top-ups from before this release are looked at too, the ones
-- older than the checking time once.
UPDATE wallet_recharge_orders
   SET next_check_at = now()
 WHERE status = 'PAYMENT_PENDING' AND provider_order_id IS NOT NULL;

-- Booked van with an offline charger: the start of the offline spell the
-- Driver and the office were already told about.
ALTER TABLE cow_roaming_booking_vans
    ADD COLUMN charger_offline_told_since timestamptz;

-- The CPO may let its van chargers go offline (NULL: not set at this level;
-- the code default is "always connected"). A Driver's answer then keeps a van
-- with an offline charger bookable for charger_check_minutes.
ALTER TABLE cow_roaming_settings
    ADD COLUMN chargers_can_go_offline boolean,
    ADD COLUMN charger_check_minutes integer,
    ADD CONSTRAINT chk_cow_roaming_settings_charger_check CHECK (charger_check_minutes BETWEEN 5 AND 30);

-- The Driver's answer to "does the charger work?", always with a position and
-- a battery level in the same reading.
ALTER TABLE cow_unit_telemetry
    ADD COLUMN charger_working boolean,
    ADD CONSTRAINT chk_cow_unit_telemetry_charger_working CHECK (charger_working IS NULL OR (
        source = 'DRIVER_APP' AND latitude IS NOT NULL AND battery_percent IS NOT NULL));

CREATE INDEX ix_cow_unit_telemetry_unit_charger_answer
    ON cow_unit_telemetry (cpo_id, unit_id, observed_at DESC, id DESC)
    WHERE charger_working IS NOT NULL;
