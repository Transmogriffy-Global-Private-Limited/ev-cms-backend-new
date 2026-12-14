-- Removes the Driver scope. Driver-scoped events lose only their Driver tag
-- (they stay out of customer feeds as tenant-wide non-availability events).
DROP INDEX IF EXISTS ix_operational_events_driver_cursor;
ALTER TABLE operational_events DROP CONSTRAINT IF EXISTS fk_operational_events_driver;
ALTER TABLE operational_events DROP COLUMN IF EXISTS driver_id;
