-- CoW Run 3A slice 3: Driver application documents.
-- One row per (application, document type). The files themselves live on
-- local disk, AES-256-GCM encrypted (DRIVER_DOCUMENT_* settings); this table
-- holds only their metadata and storage keys. Aadhaar: only the last four
-- digits are stored, never the full number, and the uploaded image must be
-- the masked Aadhaar. No existing table is changed.

CREATE TABLE cow_driver_documents (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL,
    application_id uuid NOT NULL,
    doc_type varchar(20) NOT NULL CHECK (doc_type IN ('DRIVING_LICENCE', 'EPIC', 'AADHAAR', 'PAN')),
    status varchar(20) NOT NULL CHECK (status IN ('UPLOADED', 'VERIFIED', 'REJECTED')),
    document_number varchar(20),
    aadhaar_last4 varchar(4),
    expiry_date date,
    encryption_key_id varchar(32) NOT NULL CHECK (btrim(encryption_key_id) <> ''),
    front_file_id uuid NOT NULL,
    front_content_type varchar(32) NOT NULL,
    front_size_bytes integer NOT NULL,
    front_sha256 varchar(64) NOT NULL,
    front_storage_key varchar(200) NOT NULL,
    back_file_id uuid,
    back_content_type varchar(32),
    back_size_bytes integer,
    back_sha256 varchar(64),
    back_storage_key varchar(200),
    uploaded_at timestamptz NOT NULL,
    reviewed_at timestamptz,
    reviewed_by_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    rejection_reason varchar(1000),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT fk_cow_driver_document_application FOREIGN KEY (cpo_id, application_id)
        REFERENCES cow_driver_applications(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT uq_cow_driver_document_type UNIQUE (application_id, doc_type),
    CONSTRAINT uq_cow_driver_document_front UNIQUE (front_file_id),
    CONSTRAINT uq_cow_driver_document_back UNIQUE (back_file_id),
    CONSTRAINT chk_cow_driver_document_number CHECK (
        (doc_type = 'DRIVING_LICENCE' AND document_number ~ '^[A-Z]{2}[0-9A-Z]{8,18}$' AND aadhaar_last4 IS NULL AND expiry_date IS NOT NULL)
        OR (doc_type = 'EPIC' AND document_number ~ '^[A-Z]{3}[0-9]{7}$' AND aadhaar_last4 IS NULL AND expiry_date IS NULL)
        OR (doc_type = 'PAN' AND document_number ~ '^[A-Z]{5}[0-9]{4}[A-Z]$' AND aadhaar_last4 IS NULL AND expiry_date IS NULL)
        OR (doc_type = 'AADHAAR' AND document_number IS NULL AND aadhaar_last4 ~ '^[0-9]{4}$' AND expiry_date IS NULL)),
    CONSTRAINT chk_cow_driver_document_front CHECK (
        front_content_type IN ('image/jpeg', 'image/png', 'application/pdf')
        AND front_size_bytes BETWEEN 1 AND 5242880 AND front_sha256 ~ '^[0-9a-f]{64}$'),
    CONSTRAINT chk_cow_driver_document_back CHECK (
        (back_file_id IS NULL AND back_content_type IS NULL AND back_size_bytes IS NULL AND back_sha256 IS NULL AND back_storage_key IS NULL)
        OR (back_file_id IS NOT NULL AND back_content_type IN ('image/jpeg', 'image/png', 'application/pdf')
            AND back_size_bytes BETWEEN 1 AND 5242880 AND back_sha256 ~ '^[0-9a-f]{64}$' AND back_storage_key IS NOT NULL)),
    CONSTRAINT chk_cow_driver_document_review CHECK (
        (status = 'UPLOADED' AND reviewed_at IS NULL AND reviewed_by_user_id IS NULL AND rejection_reason IS NULL)
        OR (status = 'VERIFIED' AND reviewed_at IS NOT NULL AND reviewed_by_user_id IS NOT NULL AND rejection_reason IS NULL)
        OR (status = 'REJECTED' AND reviewed_at IS NOT NULL AND reviewed_by_user_id IS NOT NULL
            AND rejection_reason IS NOT NULL AND btrim(rejection_reason) <> ''))
);
CREATE INDEX ix_cow_driver_documents_application ON cow_driver_documents (cpo_id, application_id);
