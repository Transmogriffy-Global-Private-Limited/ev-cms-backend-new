-- CoW ROAMING pick, hold and offer (ADR 0018 rules 8 to 10, 14, 24).
--
-- * A customer may send one request to several vans at once (owner,
--   2026-12-16): every picked van is offered together and the first Driver
--   to accept wins. So a booking may have several OFFERED van rows but at
--   most one ACCEPTED one; a van still has at most one live row.
-- * The 6-digit code the customer reads to the Driver is made at accept and
--   kept sealed (encrypted with the server credential key), so only that
--   customer's app can show it again. It is never stored in plain text.
-- * Taps that create (first tap, pick again) carry an Idempotency-Key; the
--   key and its booking are kept so a repeat returns the same booking.
-- * last_outcome says why the customer is back at the van list.
-- * multi_offer_max_vans caps how many vans one request may name (each van
--   offered is hidden from every other customer while the offer runs).

DROP INDEX uq_cow_roaming_booking_vans_live_booking;
CREATE UNIQUE INDEX uq_cow_roaming_booking_vans_accepted_booking ON cow_roaming_booking_vans (cpo_id, booking_id) WHERE state = 'ACCEPTED';
CREATE INDEX ix_cow_roaming_booking_vans_offered ON cow_roaming_booking_vans (cpo_id, booking_id) WHERE state = 'OFFERED';

ALTER TABLE cow_roaming_bookings
    ADD COLUMN last_outcome varchar(30),
    ADD COLUMN code_ciphertext bytea,
    ADD COLUMN code_key_id varchar(100),
    ADD COLUMN code_failed_attempts integer NOT NULL DEFAULT 0,
    ADD COLUMN code_locked_until timestamptz,
    ADD CONSTRAINT chk_cow_roaming_bookings_last_outcome CHECK (
        last_outcome IS NULL OR last_outcome IN ('DECLINED', 'EXPIRED', 'DRIVER_RELEASED', 'DRIVER_OFF_SHIFT')),
    ADD CONSTRAINT chk_cow_roaming_bookings_code CHECK (
        (code_ciphertext IS NULL AND code_key_id IS NULL)
        OR (code_ciphertext IS NOT NULL AND code_key_id IS NOT NULL AND btrim(code_key_id) <> '')),
    ADD CONSTRAINT chk_cow_roaming_bookings_code_attempts CHECK (code_failed_attempts >= 0);

ALTER TABLE cow_roaming_settings
    ADD COLUMN multi_offer_max_vans integer,
    ADD CONSTRAINT chk_cow_roaming_settings_multi_offer CHECK (multi_offer_max_vans IS NULL OR multi_offer_max_vans BETWEEN 1 AND 10);

CREATE TABLE cow_roaming_booking_requests (
    cpo_id uuid NOT NULL,
    customer_id uuid NOT NULL,
    idempotency_key varchar(120) NOT NULL,
    action varchar(10) NOT NULL,
    booking_id uuid NOT NULL,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (cpo_id, customer_id, idempotency_key),
    CONSTRAINT fk_cow_roaming_booking_requests_booking FOREIGN KEY (cpo_id, customer_id, booking_id)
        REFERENCES cow_roaming_bookings(cpo_id, customer_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_roaming_booking_requests_action CHECK (action IN ('CREATE', 'PICK')),
    CONSTRAINT chk_cow_roaming_booking_requests_key CHECK (btrim(idempotency_key) <> '')
);
CREATE INDEX ix_cow_roaming_booking_requests_booking ON cow_roaming_booking_requests (cpo_id, booking_id);
