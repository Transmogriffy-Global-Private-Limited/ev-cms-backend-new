-- The starting history rows stay: they are true, and nothing marks them
-- apart from recorded changes.
DROP INDEX IF EXISTS ix_cow_roaming_booking_invoices_cpo_issued;
DROP INDEX IF EXISTS ix_charging_session_invoices_cpo_issued;
DROP INDEX IF EXISTS ix_cow_roaming_bookings_cpo_billed;
DROP INDEX IF EXISTS ix_cow_roaming_bookings_cpo_created;
DROP INDEX IF EXISTS ix_wallet_transactions_cpo_created;
DROP INDEX IF EXISTS ix_charging_start_intents_cpo_created;
DROP INDEX IF EXISTS ix_charging_sessions_cpo_started;
DROP INDEX IF EXISTS ix_charging_sessions_cpo_settled;
