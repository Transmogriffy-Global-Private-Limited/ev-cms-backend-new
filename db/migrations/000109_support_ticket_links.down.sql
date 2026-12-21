DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM support_tickets WHERE dispute_reason IS NOT NULL) THEN
        RAISE EXCEPTION 'support tickets hold disputes; refusing to drop their links' USING ERRCODE = '55000';
    END IF;
END $$;
DROP INDEX IF EXISTS ix_support_tickets_customer_disputes;
DROP INDEX IF EXISTS uq_support_tickets_open_dispute_wallet_transaction;
DROP INDEX IF EXISTS uq_support_tickets_open_dispute_booking;
DROP INDEX IF EXISTS uq_support_tickets_open_dispute_session;
ALTER TABLE support_tickets
    DROP CONSTRAINT IF EXISTS fk_support_tickets_dispute_wallet_transaction,
    DROP CONSTRAINT IF EXISTS fk_support_tickets_dispute_booking,
    DROP CONSTRAINT IF EXISTS fk_support_tickets_dispute_session,
    DROP CONSTRAINT IF EXISTS chk_support_tickets_dispute_link,
    DROP CONSTRAINT IF EXISTS chk_support_tickets_dispute_reason,
    DROP COLUMN IF EXISTS wallet_transaction_id,
    DROP COLUMN IF EXISTS roaming_booking_id,
    DROP COLUMN IF EXISTS charging_session_id,
    DROP COLUMN IF EXISTS dispute_reason;
