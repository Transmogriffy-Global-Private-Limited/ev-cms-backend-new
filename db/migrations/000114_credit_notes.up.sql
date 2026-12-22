-- GST paper for money the office gives back. A refund or a billing mistake
-- names the charge or van booking it is about; the money given back gets a
-- credit note, money taken for a billing mistake gets a debit note (000113).

-- The bill an office action is about. Rows made before this migration name
-- none and get no paper. gst_paper says which paper the action gets:
-- TOO_LATE is a refund after 30 November following the bill's financial year,
-- when the law allows no credit note any more.
ALTER TABLE wallet_adjustments
    ADD COLUMN charging_session_id uuid,
    ADD COLUMN roaming_booking_id uuid,
    ADD COLUMN gst_paper varchar(20),
    ADD CONSTRAINT fk_wallet_adjustments_session FOREIGN KEY (cpo_id, customer_id, charging_session_id)
        REFERENCES charging_sessions(cpo_id, customer_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    ADD CONSTRAINT fk_wallet_adjustments_booking FOREIGN KEY (cpo_id, customer_id, roaming_booking_id)
        REFERENCES cow_roaming_bookings(cpo_id, customer_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    ADD CONSTRAINT chk_wallet_adjustments_bill CHECK (
        (num_nonnulls(charging_session_id, roaming_booking_id) = 0 AND gst_paper IS NULL)
        OR (num_nonnulls(charging_session_id, roaming_booking_id) = 1 AND reason_category IN ('CHARGE_REFUND', 'BILLING_MISTAKE')
            AND ((direction = 'CREDIT' AND gst_paper IN ('CREDIT_NOTE', 'TOO_LATE')) OR (direction = 'DEBIT' AND gst_paper = 'DEBIT_NOTE')))
    );
CREATE INDEX ix_wallet_adjustments_session ON wallet_adjustments (charging_session_id) WHERE charging_session_id IS NOT NULL;
CREATE INDEX ix_wallet_adjustments_booking ON wallet_adjustments (roaming_booking_id) WHERE roaming_booking_id IS NOT NULL;
CREATE INDEX ix_wallet_adjustments_paper ON wallet_adjustments (created_at, wallet_transaction_id) WHERE gst_paper IN ('CREDIT_NOTE', 'DEBIT_NOTE');

-- Credit notes: like debit notes, one per wallet row, naming the first
-- invoice, which never changes, in their own number series.
CREATE TABLE credit_note_number_sequences (
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    financial_year varchar(7) NOT NULL,
    next_serial bigint NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (cpo_id, financial_year),
    CONSTRAINT chk_credit_note_number_sequence_year CHECK (financial_year ~ '^[0-9]{2}-[0-9]{2}$'),
    CONSTRAINT chk_credit_note_number_sequence_next CHECK (next_serial BETWEEN 1 AND 1000000)
);

CREATE TABLE credit_notes (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    customer_id uuid NOT NULL REFERENCES customers(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    wallet_transaction_id uuid NOT NULL REFERENCES wallet_transactions(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    session_invoice_id uuid REFERENCES charging_session_invoices(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    booking_invoice_id uuid REFERENCES cow_roaming_booking_invoices(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    note_number varchar(16) NOT NULL,
    financial_year varchar(7) NOT NULL,
    serial bigint NOT NULL,
    issued_at timestamptz NOT NULL,
    taxable numeric(14,2) NOT NULL,
    gst numeric(14,2) NOT NULL,
    total numeric(14,2) NOT NULL,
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
    CONSTRAINT uq_credit_notes_transaction UNIQUE (wallet_transaction_id),
    CONSTRAINT uq_credit_notes_number UNIQUE (cpo_id, note_number),
    CONSTRAINT uq_credit_notes_serial UNIQUE (cpo_id, financial_year, serial),
    CONSTRAINT chk_credit_notes_one_invoice CHECK ((session_invoice_id IS NULL) <> (booking_invoice_id IS NULL)),
    CONSTRAINT chk_credit_notes_year CHECK (financial_year ~ '^[0-9]{2}-[0-9]{2}$'),
    CONSTRAINT chk_credit_notes_serial CHECK (serial BETWEEN 1 AND 999999),
    CONSTRAINT chk_credit_notes_number CHECK (note_number ~ '^CN/[0-9]{2}-[0-9]{2}/[0-9]{6}$'),
    CONSTRAINT chk_credit_notes_amounts CHECK (total > 0 AND taxable >= 0 AND gst >= 0 AND taxable + gst = total),
    CONSTRAINT chk_credit_notes_snapshot CHECK (jsonb_typeof(snapshot) = 'object'),
    CONSTRAINT chk_credit_notes_state CHECK (generation_status IN ('PENDING', 'GENERATING', 'READY', 'FAILED', 'CORRUPT')),
    CONSTRAINT chk_credit_notes_ready CHECK (
        (generation_status = 'READY' AND storage_path IS NOT NULL AND mime_type = 'application/pdf' AND file_size > 0
            AND sha256 ~ '^[0-9a-f]{64}$' AND ready_at IS NOT NULL)
        OR generation_status <> 'READY')
);
CREATE INDEX ix_credit_notes_claim ON credit_notes (generation_status, available_at, created_at);
CREATE INDEX ix_credit_notes_cpo_issued ON credit_notes (cpo_id, issued_at);
CREATE INDEX ix_credit_notes_session_invoice ON credit_notes (session_invoice_id) WHERE session_invoice_id IS NOT NULL;
CREATE INDEX ix_credit_notes_booking_invoice ON credit_notes (booking_invoice_id) WHERE booking_invoice_id IS NOT NULL;

CREATE TABLE credit_note_deliveries (
    id uuid PRIMARY KEY,
    credit_note_id uuid NOT NULL REFERENCES credit_notes(id) ON UPDATE CASCADE ON DELETE RESTRICT,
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
    CONSTRAINT uq_credit_note_deliveries_note UNIQUE (credit_note_id),
    CONSTRAINT chk_credit_note_deliveries_state CHECK (status IN ('PENDING', 'SENDING', 'SENT', 'FAILED', 'AMBIGUOUS')),
    CONSTRAINT chk_credit_note_deliveries_attempts CHECK (attempts >= 0 AND max_attempts > 0),
    CONSTRAINT chk_credit_note_deliveries_sent CHECK ((status = 'SENT' AND sent_at IS NOT NULL) OR status <> 'SENT')
);
CREATE INDEX ix_credit_note_deliveries_claim ON credit_note_deliveries (status, available_at, created_at);
