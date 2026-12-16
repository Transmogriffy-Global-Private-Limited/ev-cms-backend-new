-- Maps provider setting for ROAMING road distances (ADR 0018 rules 5, 11, 28).
-- One row says which maps provider the server calls. It is backend-only: no
-- HTTP route reads or writes it. Backend engineers change it with
-- `go run ./cmd/maps-provider set ...`, which test-calls the new provider
-- first; the running server re-reads the row every 30 seconds, so a change
-- needs no restart. A quote records the provider that made it, so a change
-- never mixes one provider's distance with another's.
-- monthly_free_quota: the provider's free lookups (matrix elements plus
-- single routes) per calendar month (UTC); NULL means no quota to watch (the
-- dummy provider). The server raises one alert per provider and month at 80%.
CREATE TABLE maps_provider_setting (
    id smallint PRIMARY KEY DEFAULT 1,
    provider varchar(40) NOT NULL,
    monthly_free_quota integer,
    version bigint NOT NULL,
    changed_by varchar(100) NOT NULL,
    changed_at timestamptz NOT NULL,
    CONSTRAINT chk_maps_provider_setting_single CHECK (id = 1),
    CONSTRAINT chk_maps_provider_setting_provider CHECK (provider ~ '^[a-z][a-z0-9_]{1,39}$'),
    CONSTRAINT chk_maps_provider_setting_quota CHECK (monthly_free_quota IS NULL OR monthly_free_quota > 0),
    CONSTRAINT chk_maps_provider_setting_version CHECK (version > 0),
    CONSTRAINT chk_maps_provider_setting_changed_by CHECK (btrim(changed_by) <> '')
);

-- The dummy provider (straight line x 1.4 at 20 km/h) needs no account and no
-- key; a real provider replaces it once one is chosen.
INSERT INTO maps_provider_setting (id, provider, monthly_free_quota, version, changed_by, changed_at)
VALUES (1, 'dummy', NULL, 1, 'migration 000102', now());

-- Every change of the setting: who, when, why, old and new values.
CREATE TABLE maps_provider_changes (
    id bigserial PRIMARY KEY,
    version bigint NOT NULL UNIQUE,
    old_provider varchar(40) NOT NULL,
    new_provider varchar(40) NOT NULL,
    old_monthly_free_quota integer,
    new_monthly_free_quota integer,
    changed_by varchar(100) NOT NULL,
    reason varchar(500) NOT NULL,
    test_call_meters integer NOT NULL,
    changed_at timestamptz NOT NULL,
    CONSTRAINT chk_maps_provider_changes_version CHECK (version > 1),
    CONSTRAINT chk_maps_provider_changes_changed_by CHECK (btrim(changed_by) <> ''),
    CONSTRAINT chk_maps_provider_changes_reason CHECK (btrim(reason) <> ''),
    CONSTRAINT chk_maps_provider_changes_test_call CHECK (test_call_meters >= 0)
);

-- Monthly usage per provider (UTC calendar month). elements counts matrix
-- elements plus single routes, which is what providers bill; calls counts
-- requests. alert_sent_at is set once when usage reaches 80% of the quota.
-- No distance, position or customer is stored here.
CREATE TABLE maps_usage_months (
    provider varchar(40) NOT NULL,
    month date NOT NULL,
    elements bigint NOT NULL,
    calls bigint NOT NULL,
    failed_calls bigint NOT NULL,
    alert_sent_at timestamptz,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (provider, month),
    CONSTRAINT chk_maps_usage_months_month CHECK (extract(day FROM month) = 1),
    CONSTRAINT chk_maps_usage_months_counts CHECK (elements >= 0 AND calls >= 0 AND failed_calls >= 0)
);
