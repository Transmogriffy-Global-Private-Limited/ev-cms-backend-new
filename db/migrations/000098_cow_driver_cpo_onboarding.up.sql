-- CPO-managed Driver onboarding (owner, 2026-12-11).
-- CPO staff now create Driver accounts and put them on the roster directly;
-- the Driver self-service signup and application flow is retired. Its tables
-- (cow_driver_signup_challenges, cow_driver_applications,
-- cow_driver_application_events, cow_driver_documents) are left untouched so
-- an older binary keeps working; a later cleanup migration drops them.
-- 1. A roster row no longer needs an application. A row without one was
--    created by CPO staff, so it always names that staff user.
-- 2. cow_driver_profiles: optional applicant details, one row per Driver,
--    every detail nullable, kept by CPO staff.
-- 3. cow_driver_labelled_documents: documents CPO staff upload for a Driver.
--    Each has a free-text label; doc_type is an optional preset whose number
--    rules match the old application documents. Files stay AES-256-GCM
--    encrypted on local disk (DRIVER_DOCUMENT_*); rows hold metadata only.
--    Aadhaar: only the last four digits, never the full number.

ALTER TABLE cow_driver_workforce
    ALTER COLUMN application_id DROP NOT NULL,
    ADD CONSTRAINT chk_cow_driver_workforce_origin CHECK (
        application_id IS NOT NULL OR activated_by_user_id IS NOT NULL);

CREATE TABLE cow_driver_profiles (
    cpo_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    legal_name varchar(255),
    date_of_birth date,
    address_line1 varchar(255),
    address_line2 varchar(255),
    city varchar(100),
    state varchar(100),
    pincode varchar(6),
    emergency_contact_name varchar(255),
    emergency_contact_phone varchar(16),
    driving_experience_years smallint,
    version bigint NOT NULL CHECK (version > 0),
    updated_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (cpo_id, driver_id),
    CONSTRAINT fk_cow_driver_profile_account FOREIGN KEY (cpo_id, driver_id)
        REFERENCES cow_driver_accounts(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_driver_profile_text CHECK (
        (legal_name IS NULL OR btrim(legal_name) <> '')
        AND (address_line1 IS NULL OR btrim(address_line1) <> '')
        AND (address_line2 IS NULL OR btrim(address_line2) <> '')
        AND (city IS NULL OR btrim(city) <> '')
        AND (state IS NULL OR btrim(state) <> '')
        AND (emergency_contact_name IS NULL OR btrim(emergency_contact_name) <> '')),
    CONSTRAINT chk_cow_driver_profile_pincode CHECK (pincode IS NULL OR pincode ~ '^[1-9][0-9]{5}$'),
    CONSTRAINT chk_cow_driver_profile_emergency_phone CHECK (
        emergency_contact_phone IS NULL OR emergency_contact_phone ~ '^\+?[0-9]{7,15}$'),
    CONSTRAINT chk_cow_driver_profile_experience CHECK (
        driving_experience_years IS NULL OR driving_experience_years BETWEEN 0 AND 60)
);

CREATE TABLE cow_driver_labelled_documents (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    label varchar(100) NOT NULL CHECK (btrim(label) <> ''),
    doc_type varchar(20) CHECK (doc_type IN ('DRIVING_LICENCE', 'EPIC', 'AADHAAR', 'PAN')),
    document_number varchar(50),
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
    uploaded_by_user_id uuid NOT NULL REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    created_at timestamptz NOT NULL,
    CONSTRAINT fk_cow_driver_labelled_document_account FOREIGN KEY (cpo_id, driver_id)
        REFERENCES cow_driver_accounts(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT uq_cow_driver_labelled_document_front UNIQUE (front_file_id),
    CONSTRAINT uq_cow_driver_labelled_document_back UNIQUE (back_file_id),
    -- A preset keeps the old application number rules, but the number is
    -- optional. Without a preset the number is free text and there is no
    -- Aadhaar field. CASE (not OR) so a NULL doc_type cannot make the check
    -- unknown and pass.
    CONSTRAINT chk_cow_driver_labelled_document_number CHECK (
        (document_number IS NULL OR btrim(document_number) <> '')
        AND (aadhaar_last4 IS NULL OR aadhaar_last4 ~ '^[0-9]{4}$')
        AND CASE COALESCE(doc_type, '')
            WHEN '' THEN aadhaar_last4 IS NULL
            WHEN 'DRIVING_LICENCE' THEN aadhaar_last4 IS NULL
                AND (document_number IS NULL OR document_number ~ '^[A-Z]{2}[0-9A-Z]{8,18}$')
            WHEN 'EPIC' THEN aadhaar_last4 IS NULL
                AND (document_number IS NULL OR document_number ~ '^[A-Z]{3}[0-9]{7}$')
            WHEN 'PAN' THEN aadhaar_last4 IS NULL
                AND (document_number IS NULL OR document_number ~ '^[A-Z]{5}[0-9]{4}[A-Z]$')
            WHEN 'AADHAAR' THEN document_number IS NULL
            ELSE false
        END),
    CONSTRAINT chk_cow_driver_labelled_document_front CHECK (
        front_content_type IN ('image/jpeg', 'image/png', 'application/pdf')
        AND front_size_bytes BETWEEN 1 AND 5242880 AND front_sha256 ~ '^[0-9a-f]{64}$'),
    CONSTRAINT chk_cow_driver_labelled_document_back CHECK (
        (back_file_id IS NULL AND back_content_type IS NULL AND back_size_bytes IS NULL AND back_sha256 IS NULL AND back_storage_key IS NULL)
        OR (back_file_id IS NOT NULL AND back_content_type IN ('image/jpeg', 'image/png', 'application/pdf')
            AND back_size_bytes BETWEEN 1 AND 5242880 AND back_sha256 ~ '^[0-9a-f]{64}$' AND back_storage_key IS NOT NULL))
);
CREATE INDEX ix_cow_driver_labelled_documents_driver ON cow_driver_labelled_documents (cpo_id, driver_id, created_at DESC, id DESC);
