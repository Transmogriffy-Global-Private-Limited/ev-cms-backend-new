-- DOWN refuses once an office action named a bill or a credit note was issued:
-- a tax paper with its number is never erased.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM credit_notes) OR EXISTS (SELECT 1 FROM wallet_adjustments WHERE gst_paper IS NOT NULL) THEN
        RAISE EXCEPTION '000114 down refused: credit notes or refunds of a bill exist'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP TABLE IF EXISTS credit_note_deliveries;
DROP TABLE IF EXISTS credit_notes;
DROP TABLE IF EXISTS credit_note_number_sequences;
ALTER TABLE wallet_adjustments
    DROP CONSTRAINT IF EXISTS chk_wallet_adjustments_bill,
    DROP CONSTRAINT IF EXISTS fk_wallet_adjustments_booking,
    DROP CONSTRAINT IF EXISTS fk_wallet_adjustments_session,
    DROP COLUMN IF EXISTS gst_paper,
    DROP COLUMN IF EXISTS roaming_booking_id,
    DROP COLUMN IF EXISTS charging_session_id;
