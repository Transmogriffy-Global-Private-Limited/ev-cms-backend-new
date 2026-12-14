-- Optional CoW Driver scope for operational events. A Driver event names
-- one Driver of the same CPO (composite key, so no cross-tenant tag).
-- Customer feeds are an allow-list: a Driver-scoped event reaches a customer
-- only when it is also scoped to that customer.
ALTER TABLE operational_events ADD COLUMN driver_id uuid;
ALTER TABLE operational_events
    ADD CONSTRAINT fk_operational_events_driver
    FOREIGN KEY (cpo_id, driver_id) REFERENCES cow_driver_accounts (cpo_id, id)
    ON UPDATE CASCADE ON DELETE RESTRICT;
CREATE INDEX ix_operational_events_driver_cursor ON operational_events (driver_id, id) WHERE driver_id IS NOT NULL;
