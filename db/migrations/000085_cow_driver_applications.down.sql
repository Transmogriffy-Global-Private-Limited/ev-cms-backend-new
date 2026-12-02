-- Safe only before any Driver application exists. Never deletes applications
-- or their history; Driver accounts (000084) are untouched.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cow_driver_applications) OR
       EXISTS (SELECT 1 FROM cow_driver_application_events) THEN
        RAISE EXCEPTION 'cannot roll back migration 85 while CoW Driver applications or their history exist';
    END IF;
END
$$;
DROP TABLE cow_driver_application_events;
DROP TABLE cow_driver_applications;
DROP FUNCTION cow_driver_application_event_immutability();
