-- DOWN refuses while any wallet is negative: the non-negative rule cannot be
-- restored over money customers already owe.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wallets WHERE balance < 0) THEN
        RAISE EXCEPTION '000094 down refused: negative wallet balances exist'
            USING ERRCODE = '55000';
    END IF;
END $$;

ALTER TABLE wallets ADD CONSTRAINT chk_wallets_balance CHECK (balance >= 0);
