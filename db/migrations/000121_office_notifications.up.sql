-- The office's notification centre (src/office).

-- One bell entry. deliver_mail and deliver_popup say it should also go out that
-- way; mailed_at and popped_at that it did (or no longer has to). A solved
-- entry stays in the list.
CREATE TABLE office_messages (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON DELETE CASCADE,
    topic varchar(40) NOT NULL,
    kind varchar(64) NOT NULL,
    title varchar(120) NOT NULL,
    line varchar(1000) NOT NULL,
    next_step text NOT NULL DEFAULT '',
    items jsonb,
    action_url text NOT NULL DEFAULT '',
    resource_type varchar(40) NOT NULL,
    resource_id varchar(64) NOT NULL,
    created_at timestamptz NOT NULL,
    solved_at timestamptz,
    deliver_mail boolean NOT NULL,
    mailed_at timestamptz,
    deliver_popup boolean NOT NULL,
    popped_at timestamptz,
    CONSTRAINT uq_office_messages_cpo_id UNIQUE (cpo_id, id),
    CONSTRAINT chk_office_messages_text CHECK (btrim(topic) <> '' AND btrim(kind) <> '' AND btrim(title) <> '' AND btrim(line) <> '')
);
CREATE INDEX ix_office_messages_page ON office_messages (cpo_id, created_at DESC, id DESC);
CREATE INDEX ix_office_messages_waiting ON office_messages (cpo_id)
    WHERE (deliver_mail AND mailed_at IS NULL) OR (deliver_popup AND popped_at IS NULL);
CREATE INDEX ix_office_messages_mailed ON office_messages (cpo_id, topic, mailed_at DESC) WHERE mailed_at IS NOT NULL;

CREATE TABLE office_message_reads (
    message_id uuid NOT NULL REFERENCES office_messages(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    read_at timestamptz NOT NULL,
    PRIMARY KEY (message_id, user_id)
);

-- What the checker has seen: one row per problem, kept for a day after it
-- closed so that one that comes back within the hour is the same problem.
-- message_id is null for problems that were already open at the first look.
CREATE TABLE office_problems (
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON DELETE CASCADE,
    problem_key varchar(300) NOT NULL,
    message_id uuid REFERENCES office_messages(id) ON DELETE SET NULL,
    opened_at timestamptz NOT NULL,
    closed_at timestamptz,
    PRIMARY KEY (cpo_id, problem_key)
);
CREATE INDEX ix_office_problems_message ON office_problems (message_id) WHERE message_id IS NOT NULL;

-- One row per CPO the checker has looked at; also its lock.
CREATE TABLE office_checks (
    cpo_id uuid PRIMARY KEY REFERENCES cpos(id) ON DELETE CASCADE,
    first_checked_at timestamptz NOT NULL,
    last_summary_on date NOT NULL
);

-- A staff member's own tick boxes. No row means the default for their role.
CREATE TABLE staff_notification_choices (
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    topic varchar(40) NOT NULL,
    email boolean NOT NULL,
    popup boolean NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (cpo_id, user_id, topic)
);
