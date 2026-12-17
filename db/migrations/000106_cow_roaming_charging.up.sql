-- CoW ROAMING charging under a booking (ADR 0018 rules 14 to 17).
--
-- stopped_by (000105) says who ended the charging. When the Driver stops it,
-- the Driver picks a reason that decides the bill: CUSTOMER_ASKED bills like
-- a customer stop (F + the larger of M and the energy); any other reason
-- bills as the operator's side (F + energy, M waived). OTHER needs a short
-- note. The reason is kept on the booking because HAL keeps the charger's
-- stop details as its own record and a re-sent stop may carry another one.

ALTER TABLE cow_roaming_bookings
    ADD COLUMN stop_reason varchar(20),
    ADD COLUMN stop_note varchar(500),
    ADD CONSTRAINT chk_cow_roaming_bookings_stop_reason CHECK (
        stop_reason IS NULL
        OR (stopped_by = 'DRIVER' AND stop_reason IN ('CUSTOMER_ASKED', 'CHARGER_FAULT', 'VAN_BATTERY_LOW', 'SAFETY', 'OTHER'))),
    ADD CONSTRAINT chk_cow_roaming_bookings_stop_note CHECK (
        (stop_reason = 'OTHER' AND stop_note IS NOT NULL AND btrim(stop_note) <> '')
        OR (stop_reason IS DISTINCT FROM 'OTHER' AND stop_note IS NULL));
