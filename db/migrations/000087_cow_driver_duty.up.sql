-- CoW Run 3A slice 4: Driver activation and duty.
-- Approving a Driver application (slice 2) now makes the Driver part of the
-- CPO's working roster (cow_driver_workforce, status ACTIVE). An ACTIVE Driver
-- may start and end duty; each shift is one cow_driver_duty_sessions row whose
-- latest possible end (max_end_at) is fixed when it starts from the CPO's
-- max continuous duty (cow_duty_policies, default 480 minutes when no row).
-- No application, document, account, charging, wallet, HAL, customer or staff
-- table is changed.

CREATE TABLE cow_driver_workforce (
    cpo_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    application_id uuid NOT NULL,
    status varchar(20) NOT NULL CHECK (status IN ('ACTIVE', 'SUSPENDED')),
    version bigint NOT NULL CHECK (version > 0),
    activated_at timestamptz NOT NULL,
    activated_by_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    suspended_at timestamptz,
    suspended_by_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    suspension_reason varchar(1000),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (cpo_id, driver_id),
    CONSTRAINT fk_cow_driver_workforce_account FOREIGN KEY (cpo_id, driver_id)
        REFERENCES cow_driver_accounts(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT fk_cow_driver_workforce_application FOREIGN KEY (cpo_id, application_id)
        REFERENCES cow_driver_applications(cpo_id, id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_driver_workforce_suspension CHECK (
        (status = 'ACTIVE' AND suspended_at IS NULL AND suspended_by_user_id IS NULL AND suspension_reason IS NULL)
        OR (status = 'SUSPENDED' AND suspended_at IS NOT NULL AND suspended_by_user_id IS NOT NULL
            AND suspension_reason IS NOT NULL AND btrim(suspension_reason) <> '')
    )
);
CREATE INDEX ix_cow_driver_workforce_cpo_status ON cow_driver_workforce (cpo_id, status, updated_at DESC);

CREATE TABLE cow_driver_duty_sessions (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    started_at timestamptz NOT NULL,
    max_end_at timestamptz NOT NULL,
    ended_at timestamptz,
    end_reason varchar(30) CHECK (end_reason IN (
        'DRIVER', 'STAFF', 'MAX_DURATION', 'SUSPENDED', 'ACCOUNT_INACTIVE', 'COW_UNAVAILABLE')),
    ended_by_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    end_note varchar(1000),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT fk_cow_driver_duty_workforce FOREIGN KEY (cpo_id, driver_id)
        REFERENCES cow_driver_workforce(cpo_id, driver_id) ON UPDATE CASCADE ON DELETE RESTRICT,
    CONSTRAINT chk_cow_driver_duty_window CHECK (max_end_at > started_at AND max_end_at <= started_at + interval '24 hours'),
    CONSTRAINT chk_cow_driver_duty_end CHECK (
        (ended_at IS NULL AND end_reason IS NULL AND ended_by_user_id IS NULL AND end_note IS NULL)
        OR (ended_at IS NOT NULL AND end_reason IS NOT NULL AND ended_at >= started_at AND ended_at <= max_end_at)
    ),
    CONSTRAINT chk_cow_driver_duty_actor CHECK (
        ended_by_user_id IS NULL OR end_reason IN ('STAFF', 'SUSPENDED')
    )
);
-- At most one open shift per Driver.
CREATE UNIQUE INDEX uq_cow_driver_duty_open ON cow_driver_duty_sessions (cpo_id, driver_id) WHERE ended_at IS NULL;
CREATE INDEX ix_cow_driver_duty_driver_started ON cow_driver_duty_sessions (cpo_id, driver_id, started_at DESC, id DESC);
CREATE INDEX ix_cow_driver_duty_open_deadline ON cow_driver_duty_sessions (max_end_at) WHERE ended_at IS NULL;

CREATE TABLE cow_duty_policies (
    cpo_id uuid PRIMARY KEY REFERENCES cpos(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    max_continuous_duty_minutes integer NOT NULL CHECK (max_continuous_duty_minutes BETWEEN 60 AND 1440),
    version bigint NOT NULL CHECK (version > 0),
    updated_by_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE RESTRICT,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL
);

-- Drivers approved before this slice become ACTIVE, the same as a new approval.
INSERT INTO cow_driver_workforce (cpo_id, driver_id, application_id, status, version,
    activated_at, activated_by_user_id, created_at, updated_at)
SELECT DISTINCT ON (a.cpo_id, a.driver_id) a.cpo_id, a.driver_id, a.id, 'ACTIVE', 1,
    coalesce(a.decided_at, a.updated_at), a.decided_by_user_id, now(), now()
FROM cow_driver_applications a
WHERE a.status = 'APPROVED'
ORDER BY a.cpo_id, a.driver_id, a.attempt_no DESC;
