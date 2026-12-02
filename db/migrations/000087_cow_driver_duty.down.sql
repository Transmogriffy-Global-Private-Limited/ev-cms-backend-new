-- Safe only before any duty, policy or staff roster change exists. Roster rows
-- created only by approval (version 1, ACTIVE) are derivable from approved
-- applications and may be dropped.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cow_driver_duty_sessions)
        OR EXISTS (SELECT 1 FROM cow_duty_policies)
        OR EXISTS (SELECT 1 FROM cow_driver_workforce WHERE version > 1 OR status <> 'ACTIVE') THEN
        RAISE EXCEPTION 'cannot roll back migration 87 while CoW Driver duty, duty policy or roster changes exist';
    END IF;
END
$$;
DROP TABLE cow_duty_policies;
DROP TABLE cow_driver_duty_sessions;
DROP TABLE cow_driver_workforce;
