-- Customer inbox: the saved copy of every customer message that has a title
-- and line (van booking messages from the notification core, support replies
-- and status changes). Unlike the live feed (operational_events, which
-- expire), a message stays until the customer's account is removed. The
-- customer can mark messages read; there is no delete.
CREATE TABLE customer_inbox_messages (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL,
    customer_id uuid NOT NULL,
    message_type varchar(64) NOT NULL,
    title varchar(120) NOT NULL,
    body varchar(500) NOT NULL,
    resource_type varchar(40) NOT NULL,
    resource_id varchar(64) NOT NULL,
    created_at timestamptz NOT NULL,
    read_at timestamptz,
    CONSTRAINT fk_customer_inbox_messages_customer FOREIGN KEY (cpo_id, customer_id)
        REFERENCES customers(cpo_id, id) ON UPDATE RESTRICT ON DELETE CASCADE,
    CONSTRAINT chk_customer_inbox_messages_text CHECK (
        btrim(message_type) <> '' AND btrim(title) <> '' AND btrim(body) <> ''
        AND btrim(resource_type) <> '' AND btrim(resource_id) <> '')
);
CREATE INDEX ix_customer_inbox_messages_page ON customer_inbox_messages (cpo_id, customer_id, created_at DESC, id DESC);
CREATE INDEX ix_customer_inbox_messages_unread ON customer_inbox_messages (cpo_id, customer_id) WHERE read_at IS NULL;
