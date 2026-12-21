-- DOWN refuses once a message was saved: customers would lose their inbox.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM customer_inbox_messages) THEN
        RAISE EXCEPTION '000108 down refused: customer inbox messages exist'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP TABLE customer_inbox_messages;
