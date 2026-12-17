-- CoW ROAMING trip, fees and money close (ADR 0018 rules 9 to 13, 16 to 20).
--
-- * Trip: set off, arrival and no-show live on the van row (000103). The
--   booking keeps when the customer was told the Driver is waiting and when
--   the office was told nothing happened after the wait.
-- * Close: a booking is billed once. bill_* hold what was billed (base, GST
--   percent and amount, total, energy), why (bill_reason) and the debit.
--   bill_status: PENDING (closed, the road distance for an en-route cancel
--   is still being looked up), BILLED (debited, an invoice follows) or FREE
--   (nothing to pay). Bookings closed before this migration keep NULL.
-- * cannot_charge_reason: the Driver's reason when the car could not be
--   charged at the door; it decides who pays (rule 13).
-- * Charging columns (restart window, failed starts, who stopped) and the
--   van's "cable stowed" and "moved early" times are used by the charging
--   step; they are added here so the booking has one schema change.
-- * Booking invoices have their own tables: a booking may have no charge at
--   all (a no-show). Their numbers come from the same per-CPO series as
--   charge invoices (invoice_number_sequences).
-- * wallet_transactions.roaming_booking_id links a booking debit to its
--   booking (no payments row: that table needs one charge).

ALTER TABLE cow_roaming_bookings
    ADD COLUMN waiting_told_at timestamptz,
    ADD COLUMN stuck_told_at timestamptz,
    ADD COLUMN cannot_charge_reason varchar(30),
    ADD COLUMN bill_status varchar(10),
    ADD COLUMN bill_reason varchar(30),
    ADD COLUMN bill_base numeric(14,2),
    ADD COLUMN bill_gst_percent numeric(5,2),
    ADD COLUMN bill_gst numeric(14,2),
    ADD COLUMN bill_total numeric(14,2),
    ADD COLUMN billed_wh bigint,
    ADD COLUMN billed_at timestamptz,
    ADD COLUMN fee_slab_ordinal smallint,
    ADD COLUMN fee_road_meters integer,
    ADD COLUMN fee_without_maps boolean NOT NULL DEFAULT false,
    ADD COLUMN bill_next_try_at timestamptz,
    ADD COLUMN bill_retry_until timestamptz,
    ADD COLUMN wallet_transaction_id uuid,
    ADD COLUMN restart_until timestamptz,
    ADD COLUMN failed_starts integer NOT NULL DEFAULT 0,
    ADD COLUMN stopped_by varchar(10),
    ADD CONSTRAINT chk_cow_roaming_bookings_cannot_charge CHECK (cannot_charge_reason IS NULL OR cannot_charge_reason IN (
        'WRONG_VEHICLE', 'WRONG_CONNECTOR', 'CAR_FULL', 'CHARGER_FAULT', 'WRONG_VAN')),
    ADD CONSTRAINT chk_cow_roaming_bookings_bill_status CHECK (
        (bill_status IS NULL AND bill_reason IS NULL AND bill_total IS NULL AND billed_at IS NULL)
        OR (bill_status = 'PENDING' AND closed_at IS NOT NULL AND bill_reason IS NOT NULL AND bill_total IS NULL
            AND bill_next_try_at IS NOT NULL AND bill_retry_until IS NOT NULL)
        OR (bill_status = 'BILLED' AND closed_at IS NOT NULL AND bill_reason IS NOT NULL AND bill_total > 0
            AND bill_base IS NOT NULL AND bill_gst_percent IS NOT NULL AND bill_gst IS NOT NULL
            AND billed_at IS NOT NULL AND wallet_transaction_id IS NOT NULL AND bill_next_try_at IS NULL)
        OR (bill_status = 'FREE' AND closed_at IS NOT NULL AND bill_reason IS NOT NULL AND bill_total = 0
            AND billed_at IS NOT NULL AND wallet_transaction_id IS NULL AND bill_next_try_at IS NULL)),
    ADD CONSTRAINT chk_cow_roaming_bookings_bill_reason CHECK (bill_reason IS NULL OR bill_reason IN (
        'EN_ROUTE_CANCEL', 'DOOR_CANCEL', 'NO_SHOW', 'CANNOT_CHARGE', 'CHARGED', 'CHARGED_FAULT', 'FREE')),
    ADD CONSTRAINT chk_cow_roaming_bookings_bill_money CHECK (
        (bill_base IS NULL OR bill_base >= 0) AND (bill_gst IS NULL OR bill_gst >= 0)
        AND (bill_gst_percent IS NULL OR bill_gst_percent BETWEEN 0 AND 100)
        AND (billed_wh IS NULL OR billed_wh >= 0)
        AND (fee_slab_ordinal IS NULL OR fee_slab_ordinal BETWEEN 1 AND 20)
        AND (fee_road_meters IS NULL OR fee_road_meters >= 0)),
    ADD CONSTRAINT chk_cow_roaming_bookings_failed_starts CHECK (failed_starts >= 0),
    ADD CONSTRAINT chk_cow_roaming_bookings_stopped_by CHECK (stopped_by IS NULL OR stopped_by IN ('CUSTOMER', 'DRIVER', 'OFFICE')),
    ADD CONSTRAINT fk_cow_roaming_bookings_wallet_transaction FOREIGN KEY (cpo_id, wallet_transaction_id)
        REFERENCES wallet_transactions(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT;
CREATE INDEX ix_cow_roaming_bookings_bill_pending ON cow_roaming_bookings (bill_next_try_at) WHERE bill_status = 'PENDING';
CREATE INDEX ix_cow_roaming_bookings_billed ON cow_roaming_bookings (billed_at) WHERE bill_status = 'BILLED';

ALTER TABLE cow_roaming_booking_vans
    ADD COLUMN cable_stowed_at timestamptz,
    ADD COLUMN moved_early_at timestamptz;

ALTER TABLE wallet_transactions
    ADD COLUMN roaming_booking_id uuid,
    ADD CONSTRAINT fk_wallet_transactions_roaming_booking FOREIGN KEY (cpo_id, roaming_booking_id)
        REFERENCES cow_roaming_bookings(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT;
CREATE INDEX ix_wallet_transactions_roaming_booking ON wallet_transactions (roaming_booking_id) WHERE roaming_booking_id IS NOT NULL;

CREATE TABLE cow_roaming_booking_invoices (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    customer_id uuid NOT NULL,
    booking_id uuid NOT NULL,
    invoice_number varchar(20) NOT NULL,
    financial_year varchar(7) NOT NULL,
    serial bigint NOT NULL,
    issued_at timestamptz NOT NULL,
    snapshot_version integer NOT NULL,
    renderer_version varchar(40) NOT NULL,
    snapshot jsonb NOT NULL,
    logo_sha256 char(64) REFERENCES invoice_assets(sha256) ON UPDATE CASCADE ON DELETE RESTRICT,
    generation_status varchar(20) NOT NULL,
    generation_attempts integer NOT NULL DEFAULT 0,
    available_at timestamptz NOT NULL,
    generation_locked_at timestamptz,
    last_generation_error varchar(500),
    storage_path varchar(500),
    mime_type varchar(100),
    file_size bigint,
    sha256 char(64),
    ready_at timestamptz,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT uq_cow_roaming_booking_invoices_booking UNIQUE (cpo_id, booking_id),
    CONSTRAINT uq_cow_roaming_booking_invoices_number UNIQUE (cpo_id, invoice_number),
    CONSTRAINT uq_cow_roaming_booking_invoices_serial UNIQUE (cpo_id, financial_year, serial),
    CONSTRAINT fk_cow_roaming_booking_invoices_booking FOREIGN KEY (cpo_id, customer_id, booking_id)
        REFERENCES cow_roaming_bookings(cpo_id, customer_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_roaming_booking_invoices_year CHECK (financial_year ~ '^[0-9]{2}-[0-9]{2}$'),
    CONSTRAINT chk_cow_roaming_booking_invoices_serial CHECK (serial BETWEEN 1 AND 999999),
    CONSTRAINT chk_cow_roaming_booking_invoices_number CHECK (invoice_number ~ '^INV/[0-9]{2}-[0-9]{2}/[0-9]{6}$'),
    CONSTRAINT chk_cow_roaming_booking_invoices_snapshot CHECK (jsonb_typeof(snapshot) = 'object'),
    CONSTRAINT chk_cow_roaming_booking_invoices_state CHECK (generation_status IN ('PENDING', 'GENERATING', 'READY', 'FAILED', 'CORRUPT')),
    CONSTRAINT chk_cow_roaming_booking_invoices_ready CHECK (
        (generation_status = 'READY' AND storage_path IS NOT NULL AND mime_type = 'application/pdf' AND file_size > 0
            AND sha256 ~ '^[0-9a-f]{64}$' AND ready_at IS NOT NULL)
        OR generation_status <> 'READY')
);
CREATE INDEX ix_cow_roaming_booking_invoices_claim ON cow_roaming_booking_invoices (generation_status, available_at, created_at);

CREATE TABLE cow_roaming_booking_invoice_deliveries (
    id uuid PRIMARY KEY,
    invoice_id uuid NOT NULL REFERENCES cow_roaming_booking_invoices(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    recipient varchar(320) NOT NULL,
    status varchar(20) NOT NULL,
    attempts integer NOT NULL DEFAULT 0,
    max_attempts integer NOT NULL DEFAULT 8,
    available_at timestamptz NOT NULL,
    locked_at timestamptz,
    last_error varchar(500),
    sent_at timestamptz,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT uq_cow_roaming_booking_invoice_deliveries_invoice UNIQUE (invoice_id),
    CONSTRAINT chk_cow_roaming_booking_invoice_deliveries_state CHECK (status IN ('PENDING', 'SENDING', 'SENT', 'FAILED', 'AMBIGUOUS')),
    CONSTRAINT chk_cow_roaming_booking_invoice_deliveries_attempts CHECK (attempts >= 0 AND max_attempts > 0),
    CONSTRAINT chk_cow_roaming_booking_invoice_deliveries_sent CHECK ((status = 'SENT' AND sent_at IS NOT NULL) OR status <> 'SENT')
);
CREATE INDEX ix_cow_roaming_booking_invoice_deliveries_claim ON cow_roaming_booking_invoice_deliveries (status, available_at, created_at);
