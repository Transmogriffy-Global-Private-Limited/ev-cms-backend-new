-- Safe only before any customer was deleted, any office wallet action was
-- made and any account-deleted mail was queued: never erases that history.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM customers WHERE status = 'DELETED') OR
       EXISTS (SELECT 1 FROM wallet_adjustments) OR
       EXISTS (SELECT 1 FROM mail_outbox WHERE template = 'CUSTOMER_ACCOUNT_DELETED') THEN
        RAISE EXCEPTION 'cannot roll back migration 110 while deleted customers, office wallet actions or account-deleted mails exist' USING ERRCODE = '55000';
    END IF;
END $$;
ALTER TABLE mail_outbox DROP CONSTRAINT IF EXISTS chk_mail_outbox_template;
ALTER TABLE mail_outbox ADD CONSTRAINT chk_mail_outbox_template CHECK (template IN ('LOGIN_OTP','PASSWORD_RESET_OTP','CUSTOMER_LOGIN_OTP','CUSTOMER_SIGNUP_OTP','CUSTOMER_PASSWORD_RESET_OTP','CPO_ADMIN_WELCOME','CPO_MEMBERSHIP_ASSIGNED','PASSWORD_CHANGE_REMINDER','PLATFORM_ADMIN_INVITE','PLATFORM_ADMIN_GRANTED','CPO_STAFF_NEW_IDENTITY','CPO_STAFF_EXISTING_IDENTITY','CPO_ONBOARDING_RESENT','CPO_STAFF_ROLE_CHANGED','CPO_STAFF_SUSPENDED','CPO_STAFF_REACTIVATED','CPO_STAFF_REVOKED','CPO_SUBSCRIPTION_EXPIRY_WARNING','CPO_SUBSCRIPTION_EXPIRED','CPO_SUPPORT_TICKET_CREATED','CPO_SUPPORT_TICKET_PLATFORM_REPLY','CPO_SUPPORT_TICKET_RESOLVED','CPO_SUPPORT_TICKET_CLOSED','CPO_SUPPORT_TICKET_REOPENED','CUSTOMER_CPO_SUPPORT_TICKET_CREATED','CUSTOMER_CPO_SUPPORT_TICKET_REPLY','CUSTOMER_CPO_SUPPORT_TICKET_STATUS_CHANGED','DRIVER_SIGNUP_OTP','DRIVER_LOGIN_OTP','DRIVER_PASSWORD_RESET_OTP')) NOT VALID;
DROP INDEX IF EXISTS uq_wallet_transactions_wallet_adjustment;
ALTER TABLE wallet_transactions
    DROP CONSTRAINT IF EXISTS chk_wallet_transactions_adjustment_alone,
    DROP CONSTRAINT IF EXISTS fk_wallet_transactions_wallet_adjustment,
    DROP COLUMN IF EXISTS wallet_adjustment_id;
DROP TABLE IF EXISTS wallet_adjustments;
ALTER TABLE customers
    DROP CONSTRAINT IF EXISTS chk_customers_block_fields,
    DROP CONSTRAINT IF EXISTS chk_customers_deleted_at,
    DROP CONSTRAINT IF EXISTS chk_customers_status;
ALTER TABLE customers ADD CONSTRAINT chk_customers_status CHECK (status IN ('ACTIVE', 'BLOCKED'));
ALTER TABLE customers
    DROP COLUMN IF EXISTS blocked_by_user_id,
    DROP COLUMN IF EXISTS blocked_at,
    DROP COLUMN IF EXISTS blocked_reason,
    DROP COLUMN IF EXISTS deleted_at;
