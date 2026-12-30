-- Notification topics. The topics themselves live in src/notify/topics.go. A
-- row here exists only once somebody changed something: no rule row means the
-- topic's own default, no choice row means "on".

-- "May people switch this off?", per CPO and topic.
CREATE TABLE notification_topic_rules (
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON DELETE CASCADE,
    topic varchar(40) NOT NULL CHECK (btrim(topic) <> ''),
    may_switch_off boolean NOT NULL,
    updated_by_user_id uuid REFERENCES users(id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (cpo_id, topic)
);

-- One person's own switch. It is kept while the CPO requires the topic, and
-- counts again once the CPO lets people choose.
CREATE TABLE customer_notification_choices (
    cpo_id uuid NOT NULL,
    customer_id uuid NOT NULL,
    topic varchar(40) NOT NULL CHECK (btrim(topic) <> ''),
    enabled boolean NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (cpo_id, customer_id, topic),
    CONSTRAINT fk_customer_notification_choices_customer FOREIGN KEY (cpo_id, customer_id)
        REFERENCES customers(cpo_id, id) ON DELETE CASCADE
);

CREATE TABLE driver_notification_choices (
    cpo_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    topic varchar(40) NOT NULL CHECK (btrim(topic) <> ''),
    enabled boolean NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (cpo_id, driver_id, topic),
    CONSTRAINT fk_driver_notification_choices_driver FOREIGN KEY (cpo_id, driver_id)
        REFERENCES cow_driver_accounts(cpo_id, id) ON DELETE CASCADE
);

-- The Driver's saved list, like customer_inbox_messages. No time limit.
CREATE TABLE driver_inbox_messages (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    message_type varchar(64) NOT NULL,
    title varchar(120) NOT NULL,
    body varchar(500) NOT NULL,
    resource_type varchar(40) NOT NULL,
    resource_id varchar(64) NOT NULL,
    created_at timestamptz NOT NULL,
    read_at timestamptz,
    CONSTRAINT fk_driver_inbox_messages_driver FOREIGN KEY (cpo_id, driver_id)
        REFERENCES cow_driver_accounts(cpo_id, id) ON DELETE CASCADE,
    CONSTRAINT chk_driver_inbox_messages_text CHECK (
        btrim(message_type) <> '' AND btrim(title) <> '' AND btrim(body) <> ''
        AND btrim(resource_type) <> '' AND btrim(resource_id) <> '')
);
CREATE INDEX ix_driver_inbox_messages_page ON driver_inbox_messages (cpo_id, driver_id, created_at DESC, id DESC);
CREATE INDEX ix_driver_inbox_messages_unread ON driver_inbox_messages (cpo_id, driver_id) WHERE read_at IS NULL;
