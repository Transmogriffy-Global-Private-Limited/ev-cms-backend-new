-- The CPO activity log reads staff and platform actions, newest first. Rows by
-- customers and Drivers have no user_id and are most of the table, so the log
-- gets an index without them.
CREATE INDEX ix_audit_logs_cpo_activity
    ON audit_logs (cpo_id, created_at DESC, id DESC)
    WHERE user_id IS NOT NULL;
