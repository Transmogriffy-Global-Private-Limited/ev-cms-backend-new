-- A CPO's own messages to its customers, sent now or once at a set time
-- (src/broadcast). SCHEDULED waits, SENDING is part way through its customers
-- (last_customer_id is how far), SENT is done, MISSED passed its time without
-- being (completely) sent, CANCELLED was called back before its time.
CREATE TABLE customer_news (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON DELETE CASCADE,
    title varchar(60) NOT NULL,
    line varchar(200) NOT NULL,
    all_customers boolean NOT NULL,
    send_at timestamptz NOT NULL,
    status varchar(16) NOT NULL,
    sent_count integer NOT NULL DEFAULT 0,
    last_customer_id uuid,
    finished_at timestamptz,
    created_by_user_id uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT uq_customer_news_cpo_id UNIQUE (cpo_id, id),
    CONSTRAINT chk_customer_news_text CHECK (btrim(title) <> '' AND btrim(line) <> ''),
    CONSTRAINT chk_customer_news_status CHECK (status IN ('SCHEDULED', 'SENDING', 'SENT', 'MISSED', 'CANCELLED')),
    CONSTRAINT chk_customer_news_finished CHECK ((finished_at IS NULL) = (status IN ('SCHEDULED', 'SENDING')))
);
CREATE INDEX ix_customer_news_page ON customer_news (cpo_id, created_at DESC, id DESC);
CREATE INDEX ix_customer_news_due ON customer_news (send_at) WHERE status IN ('SCHEDULED', 'SENDING');

-- The groups a message goes to. A group that a waiting message uses can't be
-- deleted (RESTRICT). Once the message is finished the link is cleared and only
-- the name stays.
CREATE TABLE customer_news_groups (
    news_id uuid NOT NULL,
    cpo_id uuid NOT NULL,
    position smallint NOT NULL,
    user_group_id uuid,
    group_name varchar(100) NOT NULL,
    PRIMARY KEY (news_id, position),
    CONSTRAINT fk_customer_news_groups_news FOREIGN KEY (cpo_id, news_id)
        REFERENCES customer_news(cpo_id, id) ON DELETE CASCADE,
    CONSTRAINT fk_customer_news_groups_group FOREIGN KEY (cpo_id, user_group_id)
        REFERENCES user_groups(cpo_id, id) ON DELETE RESTRICT
);
CREATE INDEX ix_customer_news_groups_group ON customer_news_groups (cpo_id, user_group_id) WHERE user_group_id IS NOT NULL;
