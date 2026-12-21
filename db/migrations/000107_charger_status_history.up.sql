-- Charger status history (uptime). The current-status tables
-- (hal_charger_runtime, hal_connector_runtime) keep only the newest report
-- from HAL. These tables keep every real change, written in the same
-- transaction that advances the current-status row, so the two never
-- disagree. A repeat of the same status is not stored. History starts on the
-- day this migration runs; earlier days cannot be filled in.
--
-- A deleted charger or connector takes its history with it (the charger
-- delete already removes the HAL runtime rows in the same transaction).
CREATE TABLE charger_connection_history (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    cpo_id uuid NOT NULL,
    charger_id uuid NOT NULL,
    connection_state varchar(16) NOT NULL,
    connection_generation bigint NOT NULL,
    connection_sequence bigint NOT NULL,
    observed_at timestamptz NOT NULL,
    recorded_at timestamptz NOT NULL,
    CONSTRAINT fk_charger_connection_history_charger FOREIGN KEY (cpo_id, charger_id)
        REFERENCES chargers(cpo_id, id) ON UPDATE RESTRICT ON DELETE CASCADE,
    CONSTRAINT chk_charger_connection_history_state CHECK (connection_state IN ('ONLINE', 'OFFLINE', 'UNKNOWN')),
    CONSTRAINT uq_charger_connection_history_sequence UNIQUE (charger_id, connection_sequence)
);
CREATE INDEX ix_charger_connection_history_cpo_observed ON charger_connection_history (cpo_id, observed_at, id);
CREATE INDEX ix_charger_connection_history_charger_observed ON charger_connection_history (charger_id, observed_at DESC, id DESC);

CREATE TABLE connector_status_history (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    cpo_id uuid NOT NULL,
    charger_id uuid NOT NULL,
    connector_id uuid NOT NULL,
    ocpp_connector_status varchar(32) NOT NULL,
    status_sequence bigint NOT NULL,
    observed_at timestamptz NOT NULL,
    recorded_at timestamptz NOT NULL,
    CONSTRAINT fk_connector_status_history_connector FOREIGN KEY (cpo_id, charger_id, connector_id)
        REFERENCES connectors(cpo_id, charger_id, id) ON UPDATE RESTRICT ON DELETE CASCADE,
    CONSTRAINT chk_connector_status_history_status CHECK (btrim(ocpp_connector_status) <> ''),
    CONSTRAINT uq_connector_status_history_sequence UNIQUE (connector_id, status_sequence)
);
CREATE INDEX ix_connector_status_history_cpo_observed ON connector_status_history (cpo_id, observed_at, id);
CREATE INDEX ix_connector_status_history_connector_observed ON connector_status_history (connector_id, observed_at DESC, id DESC);
