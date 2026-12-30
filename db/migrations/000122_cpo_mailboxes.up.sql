-- A CPO's own SMTP mailbox (src/cpomailbox). Customer and Driver mail goes out
-- through it while it works; is_working turns false after repeated failures and
-- our own mailbox takes over.
CREATE TABLE cpo_mailboxes (
    cpo_id uuid PRIMARY KEY REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE CASCADE,
    host varchar(253) NOT NULL,
    port integer NOT NULL,
    username varchar(254) NOT NULL,
    from_address varchar(254) NOT NULL,
    password_ciphertext bytea NOT NULL,
    encryption_key_id varchar(50) NOT NULL,
    is_working boolean NOT NULL DEFAULT true,
    failure_count integer NOT NULL DEFAULT 0,
    failed_at timestamptz,
    failure_reason text NOT NULL DEFAULT '',
    updated_by_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE SET NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT chk_cpo_mailboxes_port CHECK (port IN (465, 587))
);
