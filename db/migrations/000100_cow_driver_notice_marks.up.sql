-- When the duty-limit worker last told the Driver of this shift something,
-- so it never repeats a message early: the 15-minute shift-end warning (once
-- per shift) and the stale van charge and location reminders (every 30
-- minutes while no reading arrives). NULL means never sent.
ALTER TABLE cow_driver_duty_sessions
    ADD COLUMN end_warning_sent_at timestamptz,
    ADD COLUMN charge_reminded_at timestamptz,
    ADD COLUMN location_reminded_at timestamptz;
