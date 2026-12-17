-- DOWN refuses once a booking was billed or has an invoice: dropping the
-- columns would lose who paid what.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cow_roaming_bookings WHERE bill_status IS NOT NULL)
       OR EXISTS (SELECT 1 FROM cow_roaming_booking_invoices)
       OR EXISTS (SELECT 1 FROM wallet_transactions WHERE roaming_booking_id IS NOT NULL) THEN
        RAISE EXCEPTION '000105 down refused: a booking was already billed'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP TABLE cow_roaming_booking_invoice_deliveries;
DROP TABLE cow_roaming_booking_invoices;

DROP INDEX ix_wallet_transactions_roaming_booking;
ALTER TABLE wallet_transactions
    DROP CONSTRAINT fk_wallet_transactions_roaming_booking,
    DROP COLUMN roaming_booking_id;

ALTER TABLE cow_roaming_booking_vans
    DROP COLUMN moved_early_at,
    DROP COLUMN cable_stowed_at;

DROP INDEX ix_cow_roaming_bookings_billed;
DROP INDEX ix_cow_roaming_bookings_bill_pending;
ALTER TABLE cow_roaming_bookings
    DROP CONSTRAINT fk_cow_roaming_bookings_wallet_transaction,
    DROP CONSTRAINT chk_cow_roaming_bookings_stopped_by,
    DROP CONSTRAINT chk_cow_roaming_bookings_failed_starts,
    DROP CONSTRAINT chk_cow_roaming_bookings_bill_money,
    DROP CONSTRAINT chk_cow_roaming_bookings_bill_reason,
    DROP CONSTRAINT chk_cow_roaming_bookings_bill_status,
    DROP CONSTRAINT chk_cow_roaming_bookings_cannot_charge,
    DROP COLUMN stopped_by,
    DROP COLUMN failed_starts,
    DROP COLUMN restart_until,
    DROP COLUMN wallet_transaction_id,
    DROP COLUMN bill_retry_until,
    DROP COLUMN bill_next_try_at,
    DROP COLUMN fee_without_maps,
    DROP COLUMN fee_road_meters,
    DROP COLUMN fee_slab_ordinal,
    DROP COLUMN billed_at,
    DROP COLUMN billed_wh,
    DROP COLUMN bill_total,
    DROP COLUMN bill_gst,
    DROP COLUMN bill_gst_percent,
    DROP COLUMN bill_base,
    DROP COLUMN bill_reason,
    DROP COLUMN bill_status,
    DROP COLUMN cannot_charge_reason,
    DROP COLUMN stuck_told_at,
    DROP COLUMN waiting_told_at;
