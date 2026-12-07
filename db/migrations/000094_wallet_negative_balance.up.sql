-- ADR 0018 rule 19: charging overshoot past the wallet hold is debited in full,
-- so a customer wallet may go negative. Only charging settlement debits a
-- wallet; a negative balance blocks new starts until the customer tops up.
ALTER TABLE wallets DROP CONSTRAINT chk_wallets_balance;
