-- What CMS knows about a stop the charger accepted (ADR 0018 rule 23).
-- stop_accepted_at / stop_accepted_meter_wh: the first time the charger
-- answered the stop with Accepted, and the meter it had reached then. They
-- never change once set.
-- stop_ignored_at: when CMS learned that the charger kept charging after
-- accepting (HAL re-sent the stop and gave up) or later said it no longer
-- knew the transaction. Billing then stops at the accepted meter and time.
-- meter_changed_at: CMS clock of the last meter reading that rose; an
-- unchanged reading does not move it. Open rows start from their last
-- reading time.
ALTER TABLE charging_sessions
    ADD COLUMN stop_accepted_at timestamptz,
    ADD COLUMN stop_accepted_meter_wh bigint,
    ADD COLUMN stop_ignored_at timestamptz,
    ADD COLUMN meter_changed_at timestamptz,
    ADD CONSTRAINT chk_charging_sessions_stop_accepted_pair
        CHECK ((stop_accepted_at IS NULL) = (stop_accepted_meter_wh IS NULL)),
    ADD CONSTRAINT chk_charging_sessions_stop_accepted_meter
        CHECK (stop_accepted_meter_wh IS NULL OR stop_accepted_meter_wh >= meter_start_wh),
    ADD CONSTRAINT chk_charging_sessions_stop_ignored_needs_acceptance
        CHECK (stop_ignored_at IS NULL OR stop_accepted_at IS NOT NULL);

UPDATE charging_sessions
   SET meter_changed_at = meter_observed_at
 WHERE end_time IS NULL AND meter_observed_at IS NOT NULL;
