-- DOWN refuses once a note was issued: a tax paper with its number is never
-- erased.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM debit_notes) THEN
        RAISE EXCEPTION '000113 down refused: issued debit notes exist'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP INDEX IF EXISTS ix_wallet_transactions_late_extra;
DROP TABLE IF EXISTS debit_note_deliveries;
DROP TABLE IF EXISTS debit_notes;
DROP TABLE IF EXISTS debit_note_number_sequences;
