-- Safe bill for impossible readings and remembered closes (ADR 0018 rules
-- 19 and 21).
--
-- believable_meter_wh / believable_meter_at: the newest meter reading the
-- charger could physically have delivered by then. A later impossible
-- reading never replaces it.
-- reported_meter_stop_wh / reported_end_time / bill_limited_reason /
-- bill_limited_at: set together when the bill was made on a safe reading
-- instead of the one the charger reported. meter_stop_wh, end_time,
-- total_kwh and total_amount then hold what was billed.
-- close_request_*: a staff close our charger link could not answer; the
-- recovery pass finishes it. close_request_dropped_at is set when the charger
-- was still charging once the link was back, so nothing was closed.
ALTER TABLE charging_sessions
    ADD COLUMN believable_meter_wh bigint,
    ADD COLUMN believable_meter_at timestamptz,
    ADD COLUMN reported_meter_stop_wh bigint,
    ADD COLUMN reported_end_time timestamptz,
    ADD COLUMN bill_limited_reason varchar(32),
    ADD COLUMN bill_limited_at timestamptz,
    ADD COLUMN close_requested_at timestamptz,
    ADD COLUMN close_requested_by uuid,
    ADD COLUMN close_request_reason varchar(200),
    ADD COLUMN close_request_dropped_at timestamptz,
    ADD CONSTRAINT chk_charging_sessions_believable_pair
        CHECK ((believable_meter_wh IS NULL) = (believable_meter_at IS NULL)),
    ADD CONSTRAINT chk_charging_sessions_bill_limited
        CHECK ((bill_limited_reason IS NULL AND bill_limited_at IS NULL AND reported_meter_stop_wh IS NULL AND reported_end_time IS NULL)
            OR (bill_limited_reason = 'IMPOSSIBLE_READING' AND bill_limited_at IS NOT NULL AND reported_meter_stop_wh IS NOT NULL AND reported_end_time IS NOT NULL)),
    ADD CONSTRAINT chk_charging_sessions_close_request
        CHECK ((close_requested_at IS NULL AND close_requested_by IS NULL AND close_request_reason IS NULL AND close_request_dropped_at IS NULL)
            OR (close_requested_at IS NOT NULL AND close_requested_by IS NOT NULL AND close_request_reason IS NOT NULL));

CREATE INDEX ix_charging_sessions_close_requested ON charging_sessions (close_requested_at)
    WHERE close_requested_at IS NOT NULL AND close_request_dropped_at IS NULL AND end_time IS NULL;
CREATE INDEX ix_charging_sessions_cpo_bill_limited ON charging_sessions (cpo_id, bill_limited_at)
    WHERE bill_limited_at IS NOT NULL;

-- Running charges start from their latest reading; the bill checks it again.
UPDATE charging_sessions
   SET believable_meter_wh = latest_meter_wh, believable_meter_at = meter_observed_at
 WHERE end_time IS NULL AND latest_meter_wh IS NOT NULL AND meter_observed_at IS NOT NULL;
