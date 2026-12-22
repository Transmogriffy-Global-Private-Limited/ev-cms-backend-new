-- GST debit notes (ADR 0018 rules 17 and 22): the paper for money taken after
-- the invoice was made, because the charger sent its final reading late. One
-- note per late debit, naming the first invoice, which never changes. Notes
-- have their own number series per CPO and financial year.
CREATE TABLE debit_note_number_sequences (
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    financial_year varchar(7) NOT NULL,
    next_serial bigint NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (cpo_id, financial_year),
    CONSTRAINT chk_debit_note_number_sequence_year CHECK (financial_year ~ '^[0-9]{2}-[0-9]{2}$'),
    CONSTRAINT chk_debit_note_number_sequence_next CHECK (next_serial BETWEEN 1 AND 1000000)
);

CREATE TABLE debit_notes (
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
    CONSTRAINT uq_debit_notes_transaction UNIQUE (wallet_transaction_id),
    CONSTRAINT uq_debit_notes_number UNIQUE (cpo_id, note_number),
    CONSTRAINT uq_debit_notes_serial UNIQUE (cpo_id, financial_year, serial),
    CONSTRAINT chk_debit_notes_one_invoice CHECK ((session_invoice_id IS NULL) <> (booking_invoice_id IS NULL)),
    CONSTRAINT chk_debit_notes_year CHECK (financial_year ~ '^[0-9]{2}-[0-9]{2}$'),
    CONSTRAINT chk_debit_notes_serial CHECK (serial BETWEEN 1 AND 999999),
    CONSTRAINT chk_debit_notes_number CHECK (note_number ~ '^DN/[0-9]{2}-[0-9]{2}/[0-9]{6}$'),
    CONSTRAINT chk_debit_notes_amounts CHECK (total > 0 AND taxable >= 0 AND gst >= 0 AND taxable + gst = total),
    CONSTRAINT chk_debit_notes_snapshot CHECK (jsonb_typeof(snapshot) = 'object'),
    CONSTRAINT chk_debit_notes_state CHECK (generation_status IN ('PENDING', 'GENERATING', 'READY', 'FAILED', 'CORRUPT')),
    CONSTRAINT chk_debit_notes_ready CHECK (
        (generation_status = 'READY' AND storage_path IS NOT NULL AND mime_type = 'application/pdf' AND file_size > 0
            AND sha256 ~ '^[0-9a-f]{64}$' AND ready_at IS NOT NULL)
        OR generation_status <> 'READY')
);
CREATE INDEX ix_debit_notes_claim ON debit_notes (generation_status, available_at, created_at);
CREATE INDEX ix_debit_notes_cpo_issued ON debit_notes (cpo_id, issued_at);
CREATE INDEX ix_debit_notes_session_invoice ON debit_notes (session_invoice_id) WHERE session_invoice_id IS NOT NULL;
CREATE INDEX ix_debit_notes_booking_invoice ON debit_notes (booking_invoice_id) WHERE booking_invoice_id IS NOT NULL;

CREATE TABLE debit_note_deliveries (
    id uuid PRIMARY KEY,
    debit_note_id uuid NOT NULL REFERENCES debit_notes(id) ON UPDATE CASCADE ON DELETE RESTRICT,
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
    CONSTRAINT uq_debit_note_deliveries_note UNIQUE (debit_note_id),
    CONSTRAINT chk_debit_note_deliveries_state CHECK (status IN ('PENDING', 'SENDING', 'SENT', 'FAILED', 'AMBIGUOUS')),
    CONSTRAINT chk_debit_note_deliveries_attempts CHECK (attempts >= 0 AND max_attempts > 0),
    CONSTRAINT chk_debit_note_deliveries_sent CHECK ((status = 'SENT' AND sent_at IS NOT NULL) OR status <> 'SENT')
);
CREATE INDEX ix_debit_note_deliveries_claim ON debit_note_deliveries (status, available_at, created_at);

-- The late debits that need a note.
CREATE INDEX ix_wallet_transactions_late_extra ON wallet_transactions (created_at, id)
    WHERE idempotency_key LIKE 'charging-late-completion-%' OR idempotency_key LIKE 'roaming-booking-late-%';
