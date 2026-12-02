-- CoW Run 3A slice 1: Driver login plane.
-- A Driver account is CPO-scoped and lives in its own credential, challenge,
-- session and refresh-token tables. Nothing here changes staff (users /
-- auth_sessions / auth_challenges) or customer (customers / customer_auth_*)
-- authentication, the CoW module grant, charging, wallet or HAL integration.
-- Application lifecycle, documents and operational status are later slices.

CREATE TABLE cow_driver_accounts (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    email varchar(320) NOT NULL,
    password_hash varchar(255) NOT NULL,
    full_name varchar(255) NOT NULL,
    phone varchar(16),
    status varchar(20) NOT NULL CHECK (status IN ('ACTIVE', 'SUSPENDED', 'CLOSED')),
    failed_login_attempts integer NOT NULL DEFAULT 0,
    locked_until timestamptz,
    password_changed_at timestamptz NOT NULL,
    last_login_at timestamptz,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT uq_cow_driver_account_cpo_id UNIQUE (cpo_id, id),
    CONSTRAINT chk_cow_driver_email_normalized CHECK (email = lower(btrim(email)) AND email <> ''),
    CONSTRAINT chk_cow_driver_password_hash_nonblank CHECK (btrim(password_hash) <> ''),
    CONSTRAINT chk_cow_driver_full_name_nonblank CHECK (btrim(full_name) <> ''),
    CONSTRAINT chk_cow_driver_phone CHECK (phone IS NULL OR phone ~ '^\+?[0-9]{7,15}$'),
    CONSTRAINT chk_cow_driver_failed_logins CHECK (failed_login_attempts >= 0)
);
-- One Driver account per CPO and email. The same email may hold a separate
-- account at another CPO; Driver, customer and staff identities never merge.
CREATE UNIQUE INDEX uq_cow_driver_accounts_cpo_email ON cow_driver_accounts (cpo_id, email);

CREATE TABLE cow_driver_signup_challenges (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    email varchar(320) NOT NULL CHECK (email = lower(btrim(email)) AND email <> ''),
    password_hash varchar(255) NOT NULL,
    full_name varchar(255) NOT NULL CHECK (btrim(full_name) <> ''),
    phone varchar(16) CHECK (phone IS NULL OR phone ~ '^\+?[0-9]{7,15}$'),
    code_hash bytea NOT NULL,
    expires_at timestamptz NOT NULL,
    consumed_at timestamptz,
    invalidated_at timestamptz,
    attempts integer NOT NULL DEFAULT 0,
    max_attempts integer NOT NULL,
    resend_available_at timestamptz NOT NULL,
    request_ip inet,
    user_agent varchar(512) NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    CONSTRAINT chk_cow_driver_signup_attempts CHECK (attempts >= 0 AND max_attempts > 0 AND attempts <= max_attempts),
    -- A closed challenge never retains the pending password hash.
    CONSTRAINT chk_cow_driver_signup_hash_closed CHECK (
        (consumed_at IS NULL AND invalidated_at IS NULL)
        OR password_hash IN ('CONSUMED', 'INVALIDATED')
    )
);
CREATE UNIQUE INDEX uq_cow_driver_signup_open ON cow_driver_signup_challenges (cpo_id, email)
    WHERE consumed_at IS NULL AND invalidated_at IS NULL;
CREATE INDEX ix_cow_driver_signup_expires ON cow_driver_signup_challenges (expires_at);

CREATE TABLE cow_driver_auth_challenges (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    purpose varchar(30) NOT NULL CHECK (purpose IN ('DRIVER_LOGIN_2FA', 'DRIVER_PASSWORD_RESET')),
    code_hash bytea NOT NULL,
    expires_at timestamptz NOT NULL,
    consumed_at timestamptz,
    invalidated_at timestamptz,
    attempts integer NOT NULL DEFAULT 0,
    max_attempts integer NOT NULL,
    resend_available_at timestamptz NOT NULL,
    request_ip inet,
    user_agent varchar(512) NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    CONSTRAINT fk_cow_driver_auth_challenge_account FOREIGN KEY (cpo_id, driver_id)
        REFERENCES cow_driver_accounts(cpo_id, id) ON UPDATE CASCADE ON DELETE CASCADE,
    CONSTRAINT chk_cow_driver_auth_challenge_attempts CHECK (attempts >= 0 AND max_attempts > 0 AND attempts <= max_attempts)
);
CREATE UNIQUE INDEX uq_cow_driver_auth_challenge_open ON cow_driver_auth_challenges (cpo_id, driver_id, purpose)
    WHERE consumed_at IS NULL AND invalidated_at IS NULL;

CREATE TABLE cow_driver_auth_sessions (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    token_version integer NOT NULL DEFAULT 1 CHECK (token_version > 0),
    ip_address inet,
    user_agent varchar(512) NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    revoke_reason varchar(100),
    CONSTRAINT fk_cow_driver_auth_session_account FOREIGN KEY (cpo_id, driver_id)
        REFERENCES cow_driver_accounts(cpo_id, id) ON UPDATE CASCADE ON DELETE CASCADE,
    CONSTRAINT chk_cow_driver_session_expiry CHECK (expires_at > created_at),
    CONSTRAINT chk_cow_driver_session_revocation CHECK ((revoked_at IS NULL) = (revoke_reason IS NULL))
);
CREATE INDEX ix_cow_driver_auth_sessions_driver ON cow_driver_auth_sessions (cpo_id, driver_id, expires_at);

CREATE TABLE cow_driver_auth_refresh_tokens (
    id uuid PRIMARY KEY,
    session_id uuid NOT NULL REFERENCES cow_driver_auth_sessions(id) ON UPDATE CASCADE ON DELETE CASCADE,
    token_hash char(64) NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    revoked_at timestamptz,
    replacement_id uuid REFERENCES cow_driver_auth_refresh_tokens(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    created_at timestamptz NOT NULL,
    CONSTRAINT chk_cow_driver_refresh_expiry CHECK (expires_at > created_at)
);
CREATE INDEX ix_cow_driver_auth_refresh_tokens_session ON cow_driver_auth_refresh_tokens (session_id);

-- Mail catalogue: migration 72 catalogue plus the three Driver OTP templates.
ALTER TABLE mail_outbox DROP CONSTRAINT IF EXISTS chk_mail_outbox_template;
ALTER TABLE mail_outbox ADD CONSTRAINT chk_mail_outbox_template CHECK (template IN ('LOGIN_OTP','PASSWORD_RESET_OTP','CUSTOMER_LOGIN_OTP','CUSTOMER_SIGNUP_OTP','CUSTOMER_PASSWORD_RESET_OTP','CPO_ADMIN_WELCOME','CPO_MEMBERSHIP_ASSIGNED','PASSWORD_CHANGE_REMINDER','PLATFORM_ADMIN_INVITE','PLATFORM_ADMIN_GRANTED','CPO_STAFF_NEW_IDENTITY','CPO_STAFF_EXISTING_IDENTITY','CPO_ONBOARDING_RESENT','CPO_STAFF_ROLE_CHANGED','CPO_STAFF_SUSPENDED','CPO_STAFF_REACTIVATED','CPO_STAFF_REVOKED','CPO_SUBSCRIPTION_EXPIRY_WARNING','CPO_SUBSCRIPTION_EXPIRED','CPO_SUPPORT_TICKET_CREATED','CPO_SUPPORT_TICKET_PLATFORM_REPLY','CPO_SUPPORT_TICKET_RESOLVED','CPO_SUPPORT_TICKET_CLOSED','CPO_SUPPORT_TICKET_REOPENED','CUSTOMER_CPO_SUPPORT_TICKET_CREATED','CUSTOMER_CPO_SUPPORT_TICKET_REPLY','CUSTOMER_CPO_SUPPORT_TICKET_STATUS_CHANGED','DRIVER_SIGNUP_OTP','DRIVER_LOGIN_OTP','DRIVER_PASSWORD_RESET_OTP')) NOT VALID;
