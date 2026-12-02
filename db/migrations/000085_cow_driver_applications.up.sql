-- CoW Run 3A slice 2: Driver application lifecycle.
-- A Driver account (000084) owns at most one open application at a time and
-- may apply again only after its latest application ended in REJECTED or
-- WITHDRAWN. The lifecycle is append-only history plus a versioned head row.
-- Documents (3B), onboarding/profile (3C), eligibility (3D) and suspension
-- (3E) are later slices; ONBOARDING and ACTIVE are reserved here so those
-- slices do not need to widen the status CHECK. No mail, charging, wallet,
-- HAL, customer or staff table is changed.

CREATE TABLE cow_driver_applications (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    attempt_no integer NOT NULL CHECK (attempt_no > 0),
    status varchar(20) NOT NULL CHECK (status IN (
        'DRAFT', 'SUBMITTED', 'UNDER_REVIEW', 'ACTION_REQUIRED',
        'APPROVED', 'REJECTED', 'WITHDRAWN', 'ONBOARDING', 'ACTIVE')),
    version bigint NOT NULL CHECK (version > 0),
    legal_name varchar(255),
    date_of_birth date,
    phone varchar(16),
    address_line1 varchar(255),
    address_line2 varchar(255),
    city varchar(100),
    state varchar(100),
    pincode varchar(6),
    emergency_contact_name varchar(255),
    emergency_contact_phone varchar(16),
    driving_experience_years smallint,
    submitted_at timestamptz,
    review_started_at timestamptz,
    reviewer_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    decided_at timestamptz,
    decided_by_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    decision_reason varchar(1000),
    withdrawn_at timestamptz,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT fk_cow_driver_application_account FOREIGN KEY (cpo_id, driver_id)
        REFERENCES cow_driver_accounts(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT uq_cow_driver_application_cpo_id UNIQUE (cpo_id, id),
    CONSTRAINT uq_cow_driver_application_attempt UNIQUE (cpo_id, driver_id, attempt_no),
    CONSTRAINT chk_cow_driver_application_phone CHECK (phone IS NULL OR phone ~ '^\+?[0-9]{7,15}$'),
    CONSTRAINT chk_cow_driver_application_emergency_phone CHECK (emergency_contact_phone IS NULL OR emergency_contact_phone ~ '^\+?[0-9]{7,15}$'),
    CONSTRAINT chk_cow_driver_application_pincode CHECK (pincode IS NULL OR pincode ~ '^[1-9][0-9]{5}$'),
    CONSTRAINT chk_cow_driver_application_experience CHECK (driving_experience_years IS NULL OR driving_experience_years BETWEEN 0 AND 60),
    CONSTRAINT chk_cow_driver_application_reason CHECK (decision_reason IS NULL OR btrim(decision_reason) <> ''),
    -- Every submitted-or-later status carries every required applicant field.
    -- A DRAFT may be incomplete, and so may a WITHDRAWN draft.
    CONSTRAINT chk_cow_driver_application_complete CHECK (
        status IN ('DRAFT', 'WITHDRAWN') OR (
            legal_name IS NOT NULL AND btrim(legal_name) <> '' AND date_of_birth IS NOT NULL
            AND phone IS NOT NULL AND address_line1 IS NOT NULL AND btrim(address_line1) <> ''
            AND city IS NOT NULL AND btrim(city) <> '' AND state IS NOT NULL AND pincode IS NOT NULL
            AND emergency_contact_name IS NOT NULL AND btrim(emergency_contact_name) <> ''
            AND emergency_contact_phone IS NOT NULL AND driving_experience_years IS NOT NULL
            AND submitted_at IS NOT NULL)),
    CONSTRAINT chk_cow_driver_application_review CHECK (
        status NOT IN ('UNDER_REVIEW', 'ACTION_REQUIRED', 'APPROVED', 'REJECTED', 'ONBOARDING', 'ACTIVE')
        OR (review_started_at IS NOT NULL AND reviewer_user_id IS NOT NULL)),
    CONSTRAINT chk_cow_driver_application_decision CHECK (
        status NOT IN ('ACTION_REQUIRED', 'APPROVED', 'REJECTED', 'ONBOARDING', 'ACTIVE')
        OR (decided_at IS NOT NULL AND decided_by_user_id IS NOT NULL)),
    CONSTRAINT chk_cow_driver_application_reason_required CHECK (
        status NOT IN ('ACTION_REQUIRED', 'REJECTED') OR decision_reason IS NOT NULL),
    CONSTRAINT chk_cow_driver_application_withdrawn CHECK ((status = 'WITHDRAWN') = (withdrawn_at IS NOT NULL))
);
-- At most one open (non-terminal-failure) application per Driver account.
CREATE UNIQUE INDEX uq_cow_driver_application_open ON cow_driver_applications (cpo_id, driver_id)
    WHERE status NOT IN ('REJECTED', 'WITHDRAWN');
CREATE INDEX ix_cow_driver_applications_queue ON cow_driver_applications (cpo_id, status, updated_at DESC, id DESC);

CREATE TABLE cow_driver_application_events (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL,
    application_id uuid NOT NULL,
    version bigint NOT NULL CHECK (version > 0),
    from_status varchar(20),
    to_status varchar(20) NOT NULL,
    actor_type varchar(20) NOT NULL CHECK (actor_type IN ('DRIVER', 'CPO_STAFF')),
    actor_driver_id uuid,
    actor_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    reason varchar(1000),
    occurred_at timestamptz NOT NULL,
    CONSTRAINT fk_cow_driver_application_event_application FOREIGN KEY (cpo_id, application_id)
        REFERENCES cow_driver_applications(cpo_id, id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT uq_cow_driver_application_event_version UNIQUE (application_id, version),
    CONSTRAINT chk_cow_driver_application_event_actor CHECK (
        (actor_type = 'DRIVER' AND actor_driver_id IS NOT NULL AND actor_user_id IS NULL)
        OR (actor_type = 'CPO_STAFF' AND actor_user_id IS NOT NULL AND actor_driver_id IS NULL)),
    CONSTRAINT chk_cow_driver_application_event_change CHECK (from_status IS NULL OR from_status <> to_status)
);
CREATE INDEX ix_cow_driver_application_events_application ON cow_driver_application_events (application_id, version);

CREATE FUNCTION cow_driver_application_event_immutability() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'CoW Driver application events are append-only';
END;
$$;
CREATE TRIGGER trg_cow_driver_application_events_immutable
    BEFORE UPDATE OR DELETE ON cow_driver_application_events
    FOR EACH ROW EXECUTE FUNCTION cow_driver_application_event_immutability();
