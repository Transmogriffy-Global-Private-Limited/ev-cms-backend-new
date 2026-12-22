-- CPO analytics base.
--
-- 1. Date indexes: every analytics view reads one CPO's rows for a range of
--    days.
CREATE INDEX ix_charging_sessions_cpo_settled ON charging_sessions (cpo_id, settled_at) WHERE settled_at IS NOT NULL;
CREATE INDEX ix_charging_sessions_cpo_started ON charging_sessions (cpo_id, start_time);
CREATE INDEX ix_charging_start_intents_cpo_created ON charging_start_intents (cpo_id, created_at);
CREATE INDEX ix_wallet_transactions_cpo_created ON wallet_transactions (cpo_id, created_at);
CREATE INDEX ix_cow_roaming_bookings_cpo_created ON cow_roaming_bookings (cpo_id, created_at);
CREATE INDEX ix_cow_roaming_bookings_cpo_billed ON cow_roaming_bookings (cpo_id, billed_at) WHERE billed_at IS NOT NULL;
CREATE INDEX ix_charging_session_invoices_cpo_issued ON charging_session_invoices (cpo_id, issued_at);
CREATE INDEX ix_cow_roaming_booking_invoices_cpo_issued ON cow_roaming_booking_invoices (cpo_id, issued_at);

-- 2. Starting rows for the status history (000107), which stores only
--    changes. A charger or connector with no row has not changed since
--    000107 ran, so its current status was already true at that moment.
--    One that did change keeps its first recorded row; the time before it
--    stays unknown.
INSERT INTO charger_connection_history (cpo_id, charger_id, connection_state, connection_generation, connection_sequence, observed_at, recorded_at)
SELECT r.cpo_id, r.cms_charger_id, r.connection_state, r.connection_generation, r.connection_sequence, m.applied_at, now()
FROM hal_charger_runtime r
JOIN chargers c ON c.id = r.cms_charger_id AND c.cpo_id = r.cpo_id
JOIN schema_migrations m ON m.version = '000107_charger_status_history.up.sql'
WHERE NOT EXISTS (SELECT 1 FROM charger_connection_history h WHERE h.charger_id = r.cms_charger_id);

INSERT INTO connector_status_history (cpo_id, charger_id, connector_id, ocpp_connector_status, status_sequence, observed_at, recorded_at)
SELECT r.cpo_id, r.cms_charger_id, r.cms_connector_id, r.ocpp_connector_status, r.connector_status_sequence, m.applied_at, now()
FROM hal_connector_runtime r
JOIN connectors c ON c.id = r.cms_connector_id AND c.charger_id = r.cms_charger_id AND c.cpo_id = r.cpo_id
JOIN schema_migrations m ON m.version = '000107_charger_status_history.up.sql'
WHERE btrim(r.ocpp_connector_status) <> ''
  AND NOT EXISTS (SELECT 1 FROM connector_status_history h WHERE h.connector_id = r.cms_connector_id);
