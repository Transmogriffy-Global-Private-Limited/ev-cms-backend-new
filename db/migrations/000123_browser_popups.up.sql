-- Browser pop-ups for the office (src/webpush).

-- The one key pair that proves to browsers' push services that a pop-up is
-- ours. Made at the first start; replacing it would end every subscription.
CREATE TABLE web_push_keys (
    id smallint PRIMARY KEY DEFAULT 1,
    public_key text NOT NULL,
    private_ciphertext bytea NOT NULL,
    encryption_key_id varchar(50) NOT NULL,
    created_at timestamptz NOT NULL,
    CONSTRAINT chk_web_push_keys_single CHECK (id = 1)
);

-- One row per browser that has pop-ups on. The endpoint belongs to one person
-- at a time: whoever turned pop-ups on last in that browser.
CREATE TABLE staff_push_subscriptions (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    endpoint text NOT NULL,
    p256dh text NOT NULL,
    auth text NOT NULL,
    created_at timestamptz NOT NULL,
    CONSTRAINT uq_staff_push_subscriptions_endpoint UNIQUE (endpoint)
);
CREATE INDEX ix_staff_push_subscriptions_user ON staff_push_subscriptions (cpo_id, user_id, created_at DESC);
