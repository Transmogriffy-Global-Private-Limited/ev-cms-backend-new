-- CoW commercial C1: versioned plan offering and per-period *proposal* only.
-- Nothing in this migration changes effective CoW access, billing, worker
-- behaviour, the existing module switch, or any historic subscription row.
-- No generic retired_commercial tables are restored.

CREATE TABLE cow_plan_addon_offerings (
    plan_version_id uuid PRIMARY KEY REFERENCES subscription_plan_versions(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    mode varchar(20) NOT NULL CHECK (mode IN ('NOT_OFFERED', 'INCLUDED', 'PAID_ADDON')),
    price_minor bigint NOT NULL CHECK (price_minor >= 0),
    version bigint NOT NULL CHECK (version > 0),
    changed_by_user_id uuid NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    reason varchar(500) NOT NULL CHECK (octet_length(btrim(reason)) BETWEEN 3 AND 500),
    changed_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL,
    CONSTRAINT chk_cow_plan_offering_price CHECK (
        (mode = 'PAID_ADDON' AND price_minor > 0) OR
        (mode <> 'PAID_ADDON' AND price_minor = 0)
    )
);

-- PostgreSQL must protect child rows as strongly as their published parent
-- even against INSERT of a new child after publication.
CREATE FUNCTION cow_plan_offering_write_guard() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE parent_status varchar(20);
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'CoW plan offering history must not be deleted';
    END IF;
    SELECT status INTO parent_status FROM subscription_plan_versions
     WHERE id = NEW.plan_version_id FOR SHARE;
    IF parent_status IS DISTINCT FROM 'DRAFT' THEN
        RAISE EXCEPTION 'CoW offering cannot modify a non-draft plan version';
    END IF;
    IF TG_OP = 'INSERT' THEN
        IF NEW.version <> 1 THEN RAISE EXCEPTION 'CoW offering starts at version 1'; END IF;
    ELSE
        IF NEW.plan_version_id <> OLD.plan_version_id OR
           NEW.created_at <> OLD.created_at OR NEW.version <> OLD.version + 1 THEN
            RAISE EXCEPTION 'CoW plan offering identity/version invariant violated';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER trg_cow_plan_offering_guard
    BEFORE INSERT OR UPDATE OR DELETE ON cow_plan_addon_offerings
    FOR EACH ROW EXECUTE FUNCTION cow_plan_offering_write_guard();

CREATE TABLE cow_plan_addon_offering_events (
    id uuid PRIMARY KEY,
    plan_version_id uuid NOT NULL REFERENCES cow_plan_addon_offerings(plan_version_id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    version bigint NOT NULL CHECK (version > 0),
    old_mode varchar(20) NOT NULL CHECK (old_mode IN ('NOT_OFFERED','INCLUDED','PAID_ADDON')),
    new_mode varchar(20) NOT NULL CHECK (new_mode IN ('NOT_OFFERED','INCLUDED','PAID_ADDON')),
    old_price_minor bigint NOT NULL CHECK (old_price_minor >= 0),
    new_price_minor bigint NOT NULL CHECK (new_price_minor >= 0),
    actor_user_id uuid NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    reason varchar(500) NOT NULL CHECK (octet_length(btrim(reason)) BETWEEN 3 AND 500),
    occurred_at timestamptz NOT NULL,
    CONSTRAINT uq_cow_plan_offering_event_version UNIQUE (plan_version_id, version),
    CONSTRAINT chk_cow_plan_offering_actual_change CHECK (old_mode <> new_mode OR old_price_minor <> new_price_minor)
);

CREATE TABLE cow_subscription_addon_proposals (
    id uuid PRIMARY KEY,
    cpo_id uuid NOT NULL REFERENCES cpos(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    subscription_id uuid NOT NULL REFERENCES cpo_subscriptions(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    period_sequence bigint NOT NULL CHECK (period_sequence > 0),
    plan_version_id uuid NOT NULL REFERENCES subscription_plan_versions(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    mode varchar(20) NOT NULL CHECK (mode IN ('NOT_OFFERED','INCLUDED','PAID_ADDON')),
    price_minor bigint NOT NULL CHECK (price_minor >= 0),
    version bigint NOT NULL CHECK (version > 0),
    changed_by_user_id uuid NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    reason varchar(500) NOT NULL CHECK (octet_length(btrim(reason)) BETWEEN 3 AND 500),
    changed_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL,
    CONSTRAINT uq_cow_subscription_addon_period UNIQUE (subscription_id, period_sequence),
    CONSTRAINT chk_cow_subscription_proposal_price CHECK (
        (mode = 'PAID_ADDON' AND price_minor > 0) OR
        (mode <> 'PAID_ADDON' AND price_minor = 0)
    )
);
CREATE INDEX ix_cow_subscription_addon_cpo ON cow_subscription_addon_proposals(cpo_id, changed_at DESC);

-- A proposal must be attached to the ACTUAL current period of its parent,
-- under a lock shared with the parent's lifecycle mutation row lock.
-- Historic periods become read-only automatically after renewal/plan change.
CREATE FUNCTION cow_subscription_proposal_write_guard() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE parent_row cpo_subscriptions%ROWTYPE;
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'CoW subscription proposal history must not be deleted';
    END IF;
    SELECT * INTO parent_row FROM cpo_subscriptions
     WHERE id = NEW.subscription_id FOR SHARE;
    IF NOT FOUND OR parent_row.cpo_id <> NEW.cpo_id OR
       parent_row.plan_version_id <> NEW.plan_version_id OR
       parent_row.current_period_sequence <> NEW.period_sequence OR
       parent_row.status NOT IN ('TRIAL','ACTIVE','PAUSED','PAST_DUE') THEN
        RAISE EXCEPTION 'CoW proposal must match current subscription, tenant, plan and period';
    END IF;
    IF TG_OP = 'INSERT' THEN
        IF NEW.version <> 1 THEN RAISE EXCEPTION 'CoW proposal starts at version 1'; END IF;
    ELSE
        IF NEW.id <> OLD.id OR NEW.subscription_id <> OLD.subscription_id OR
           NEW.cpo_id <> OLD.cpo_id OR NEW.period_sequence <> OLD.period_sequence OR
           NEW.plan_version_id <> OLD.plan_version_id OR NEW.created_at <> OLD.created_at OR
           NEW.version <> OLD.version + 1 THEN
            RAISE EXCEPTION 'CoW proposal identity/version invariant violated';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER trg_cow_subscription_proposal_guard
    BEFORE INSERT OR UPDATE OR DELETE ON cow_subscription_addon_proposals
    FOR EACH ROW EXECUTE FUNCTION cow_subscription_proposal_write_guard();

CREATE TABLE cow_subscription_addon_proposal_events (
    id uuid PRIMARY KEY,
    proposal_id uuid NOT NULL REFERENCES cow_subscription_addon_proposals(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    version bigint NOT NULL CHECK (version > 0),
    old_mode varchar(20) NOT NULL CHECK (old_mode IN ('NOT_OFFERED','INCLUDED','PAID_ADDON')),
    new_mode varchar(20) NOT NULL CHECK (new_mode IN ('NOT_OFFERED','INCLUDED','PAID_ADDON')),
    old_price_minor bigint NOT NULL CHECK (old_price_minor >= 0),
    new_price_minor bigint NOT NULL CHECK (new_price_minor >= 0),
    actor_user_id uuid NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    reason varchar(500) NOT NULL CHECK (octet_length(btrim(reason)) BETWEEN 3 AND 500),
    occurred_at timestamptz NOT NULL,
    CONSTRAINT uq_cow_subscription_proposal_event_version UNIQUE (proposal_id, version),
    CONSTRAINT chk_cow_subscription_proposal_actual_change CHECK (old_mode <> new_mode OR old_price_minor <> new_price_minor)
);

CREATE FUNCTION cow_addon_event_immutability() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'CoW add-on events are append-only';
END;
$$;
CREATE TRIGGER trg_cow_plan_addon_events_immutable
    BEFORE UPDATE OR DELETE ON cow_plan_addon_offering_events
    FOR EACH ROW EXECUTE FUNCTION cow_addon_event_immutability();
CREATE TRIGGER trg_cow_subscription_addon_events_immutable
    BEFORE UPDATE OR DELETE ON cow_subscription_addon_proposal_events
    FOR EACH ROW EXECUTE FUNCTION cow_addon_event_immutability();
