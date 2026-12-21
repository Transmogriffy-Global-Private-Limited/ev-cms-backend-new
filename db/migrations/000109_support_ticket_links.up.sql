-- Disputes: a customer support ticket may name one charging session, van
-- booking or wallet row of the same customer, with a reason from a fixed list.
-- Only one dispute per item may be open (OPEN or IN_PROGRESS) at a time.
ALTER TABLE support_tickets
    ADD COLUMN dispute_reason varchar(40),
    ADD COLUMN charging_session_id uuid,
    ADD COLUMN roaming_booking_id uuid,
    ADD COLUMN wallet_transaction_id uuid,
    ADD CONSTRAINT chk_support_tickets_dispute_reason CHECK (dispute_reason IS NULL OR dispute_reason IN ('CHARGED_TWICE', 'WRONG_AMOUNT', 'FAILED_BUT_BILLED', 'REFUND_NOT_RECEIVED', 'OTHER')),
    ADD CONSTRAINT chk_support_tickets_dispute_link CHECK (
        (dispute_reason IS NULL AND num_nonnulls(charging_session_id, roaming_booking_id, wallet_transaction_id) = 0)
        OR (dispute_reason IS NOT NULL AND channel = 'CUSTOMER_CPO' AND num_nonnulls(charging_session_id, roaming_booking_id, wallet_transaction_id) = 1)
    ),
    ADD CONSTRAINT fk_support_tickets_dispute_session FOREIGN KEY (cpo_id, customer_id, charging_session_id)
        REFERENCES charging_sessions(cpo_id, customer_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    ADD CONSTRAINT fk_support_tickets_dispute_booking FOREIGN KEY (cpo_id, customer_id, roaming_booking_id)
        REFERENCES cow_roaming_bookings(cpo_id, customer_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    ADD CONSTRAINT fk_support_tickets_dispute_wallet_transaction FOREIGN KEY (cpo_id, wallet_transaction_id)
        REFERENCES wallet_transactions(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT;

CREATE UNIQUE INDEX uq_support_tickets_open_dispute_session ON support_tickets (charging_session_id)
    WHERE charging_session_id IS NOT NULL AND status IN ('OPEN', 'IN_PROGRESS');
CREATE UNIQUE INDEX uq_support_tickets_open_dispute_booking ON support_tickets (roaming_booking_id)
    WHERE roaming_booking_id IS NOT NULL AND status IN ('OPEN', 'IN_PROGRESS');
CREATE UNIQUE INDEX uq_support_tickets_open_dispute_wallet_transaction ON support_tickets (wallet_transaction_id)
    WHERE wallet_transaction_id IS NOT NULL AND status IN ('OPEN', 'IN_PROGRESS');
CREATE INDEX ix_support_tickets_customer_disputes ON support_tickets (cpo_id, updated_at DESC, id DESC)
    WHERE channel = 'CUSTOMER_CPO' AND dispute_reason IS NOT NULL;
