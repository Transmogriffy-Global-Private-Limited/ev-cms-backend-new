-- Wallet + accounts: office wallet credits and corrections, blocking a
-- customer, and a customer deleting their own account.

-- Customers: DELETED status (set once, never undone) with its time, and the
-- current block's reason, time and staff member (cleared on unblock; the
-- history lives in audit_logs).
ALTER TABLE customers
    ADD COLUMN deleted_at timestamptz,
    ADD COLUMN blocked_reason varchar(500),
    ADD COLUMN blocked_at timestamptz,
    ADD COLUMN blocked_by_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT;
ALTER TABLE customers DROP CONSTRAINT IF EXISTS chk_customers_status;
ALTER TABLE customers
    ADD CONSTRAINT chk_customers_status CHECK (status IN ('ACTIVE', 'BLOCKED', 'DELETED')),
    ADD CONSTRAINT chk_customers_deleted_at CHECK ((status = 'DELETED') = (deleted_at IS NOT NULL)),
    ADD CONSTRAINT chk_customers_block_fields CHECK (
        status = 'BLOCKED' OR (blocked_reason IS NULL AND blocked_at IS NULL AND blocked_by_user_id IS NULL)
    );

-- One office credit or correction. Each has exactly one wallet row
-- (wallet_transactions.wallet_adjustment_id points back). The staff note is
-- internal; the customer sees the category only.
CREATE TABLE wallet_adjustments (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    customer_id uuid NOT NULL,
    wallet_id uuid NOT NULL,
    wallet_transaction_id uuid NOT NULL,
    action varchar(20) NOT NULL,
    direction varchar(10) NOT NULL,
    amount numeric(14,2) NOT NULL,
    reason_category varchar(40) NOT NULL,
    note varchar(500) NOT NULL,
    support_ticket_id uuid,
    created_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    created_at timestamptz NOT NULL,
    CONSTRAINT uq_wallet_adjustments_cpo_id UNIQUE (cpo_id, id),
    CONSTRAINT uq_wallet_adjustments_wallet_transaction UNIQUE (wallet_transaction_id),
    CONSTRAINT chk_wallet_adjustments_action CHECK (action IN ('CREDIT_OFFICE', 'CORRECTION')),
    CONSTRAINT chk_wallet_adjustments_direction CHECK (direction IN ('CREDIT', 'DEBIT')),
    CONSTRAINT chk_wallet_adjustments_credit_adds CHECK (action = 'CORRECTION' OR direction = 'CREDIT'),
    CONSTRAINT chk_wallet_adjustments_amount CHECK (amount > 0),
    CONSTRAINT chk_wallet_adjustments_reason CHECK (reason_category IN (
        'GOODWILL', 'CHARGE_REFUND', 'BILLING_MISTAKE', 'PAID_NOT_CREDITED',
        'RETURNED_OUTSIDE_APP', 'WRITE_OFF', 'OTHER')),
    CONSTRAINT chk_wallet_adjustments_note CHECK (char_length(btrim(note)) BETWEEN 5 AND 500),
    CONSTRAINT fk_wallet_adjustments_wallet FOREIGN KEY (cpo_id, customer_id, wallet_id)
        REFERENCES wallets(cpo_id, customer_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_wallet_adjustments_wallet_transaction FOREIGN KEY (cpo_id, wallet_transaction_id)
        REFERENCES wallet_transactions(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_wallet_adjustments_support_ticket FOREIGN KEY (support_ticket_id, customer_id)
        REFERENCES support_tickets(id, customer_id) ON UPDATE CASCADE ON DELETE RESTRICT
);
CREATE INDEX ix_wallet_adjustments_customer ON wallet_adjustments (cpo_id, customer_id, created_at DESC);

-- The wallet row of an office action names it, and never also names a
-- charge, a booking or a top-up.
ALTER TABLE wallet_transactions
    ADD COLUMN wallet_adjustment_id uuid,
    ADD CONSTRAINT fk_wallet_transactions_wallet_adjustment FOREIGN KEY (cpo_id, wallet_adjustment_id)
        REFERENCES wallet_adjustments(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    ADD CONSTRAINT chk_wallet_transactions_adjustment_alone CHECK (
        wallet_adjustment_id IS NULL OR num_nonnulls(session_id, roaming_booking_id, recharge_order_id) = 0
    );
CREATE UNIQUE INDEX uq_wallet_transactions_wallet_adjustment ON wallet_transactions (wallet_adjustment_id)
    WHERE wallet_adjustment_id IS NOT NULL;

-- Mail catalogue: migration 84 catalogue plus the account-deleted mail.
ALTER TABLE mail_outbox DROP CONSTRAINT IF EXISTS chk_mail_outbox_template;
ALTER TABLE mail_outbox ADD CONSTRAINT chk_mail_outbox_template CHECK (template IN ('LOGIN_OTP','PASSWORD_RESET_OTP','CUSTOMER_LOGIN_OTP','CUSTOMER_SIGNUP_OTP','CUSTOMER_PASSWORD_RESET_OTP','CPO_ADMIN_WELCOME','CPO_MEMBERSHIP_ASSIGNED','PASSWORD_CHANGE_REMINDER','PLATFORM_ADMIN_INVITE','PLATFORM_ADMIN_GRANTED','CPO_STAFF_NEW_IDENTITY','CPO_STAFF_EXISTING_IDENTITY','CPO_ONBOARDING_RESENT','CPO_STAFF_ROLE_CHANGED','CPO_STAFF_SUSPENDED','CPO_STAFF_REACTIVATED','CPO_STAFF_REVOKED','CPO_SUBSCRIPTION_EXPIRY_WARNING','CPO_SUBSCRIPTION_EXPIRED','CPO_SUPPORT_TICKET_CREATED','CPO_SUPPORT_TICKET_PLATFORM_REPLY','CPO_SUPPORT_TICKET_RESOLVED','CPO_SUPPORT_TICKET_CLOSED','CPO_SUPPORT_TICKET_REOPENED','CUSTOMER_CPO_SUPPORT_TICKET_CREATED','CUSTOMER_CPO_SUPPORT_TICKET_REPLY','CUSTOMER_CPO_SUPPORT_TICKET_STATUS_CHANGED','DRIVER_SIGNUP_OTP','DRIVER_LOGIN_OTP','DRIVER_PASSWORD_RESET_OTP','CUSTOMER_ACCOUNT_DELETED')) NOT VALID;
