package db

import (
	"testing"

	"github.com/google/uuid"
)

// 000111 gives every charger and connector that has not changed since the
// recorder started (000107) one starting row, and leaves the others alone.
func TestAnalyticsBaseStartingRowsWithPostgreSQL(t *testing.T) {
	ctx, tx := preCoWTestTx(t)
	mustSQL(t, ctx, tx, `
CREATE TABLE schema_migrations(version text PRIMARY KEY, applied_at timestamptz NOT NULL);
INSERT INTO schema_migrations VALUES ('000107_charger_status_history.up.sql', '2026-12-21T06:00:00Z');
CREATE TABLE chargers(cpo_id uuid NOT NULL, id uuid PRIMARY KEY, UNIQUE(cpo_id,id));
CREATE TABLE connectors(cpo_id uuid NOT NULL, charger_id uuid NOT NULL, id uuid PRIMARY KEY, UNIQUE(cpo_id,charger_id,id));
CREATE TABLE hal_charger_runtime(cms_charger_id uuid PRIMARY KEY, cpo_id uuid, connection_state varchar(16), connection_generation bigint, connection_sequence bigint);
CREATE TABLE hal_connector_runtime(cms_connector_id uuid PRIMARY KEY, cms_charger_id uuid, cpo_id uuid, ocpp_connector_status varchar(32), connector_status_sequence bigint);
CREATE TABLE charging_sessions(cpo_id uuid, settled_at timestamptz, start_time timestamptz);
CREATE TABLE charging_start_intents(cpo_id uuid, created_at timestamptz);
CREATE TABLE wallet_transactions(cpo_id uuid, created_at timestamptz);
CREATE TABLE cow_roaming_bookings(cpo_id uuid, created_at timestamptz, billed_at timestamptz);
CREATE TABLE charging_session_invoices(cpo_id uuid, issued_at timestamptz);
CREATE TABLE cow_roaming_booking_invoices(cpo_id uuid, issued_at timestamptz);`)
	applyPreCoWMigration(t, ctx, tx, "000107_charger_status_history")
	cpo, quiet, changed := uuid.New(), uuid.New(), uuid.New()
	quietPlug, changedPlug, silentPlug := uuid.New(), uuid.New(), uuid.New()
	mustSQL(t, ctx, tx, `INSERT INTO chargers VALUES ($1,$2),($1,$3)`, cpo, quiet, changed)
	mustSQL(t, ctx, tx, `INSERT INTO connectors VALUES ($1,$2,$3),($1,$4,$5),($1,$4,$6)`, cpo, quiet, quietPlug, changed, changedPlug, silentPlug)
	mustSQL(t, ctx, tx, `INSERT INTO hal_charger_runtime VALUES ($1,$3,'ONLINE',1,7),($2,$3,'OFFLINE',2,9)`, quiet, changed, cpo)
	mustSQL(t, ctx, tx, `INSERT INTO hal_connector_runtime VALUES ($1,$2,$5,'Available',4),($3,$4,$5,'Faulted',6),($6,$4,$5,'',0)`,
		quietPlug, quiet, changedPlug, changed, cpo, silentPlug)
	mustSQL(t, ctx, tx, `INSERT INTO charger_connection_history (cpo_id,charger_id,connection_state,connection_generation,connection_sequence,observed_at,recorded_at)
        VALUES ($1,$2,'OFFLINE',2,9,'2026-12-21T09:00:00Z',now())`, cpo, changed)
	mustSQL(t, ctx, tx, `INSERT INTO connector_status_history (cpo_id,charger_id,connector_id,ocpp_connector_status,status_sequence,observed_at,recorded_at)
        VALUES ($1,$2,$3,'Faulted',6,'2026-12-21T09:00:00Z',now())`, cpo, changed, changedPlug)

	check := func(stage string) {
		t.Helper()
		for _, c := range []struct {
			what, query string
			id          uuid.UUID
			want        int
		}{
			{"quiet charger starting row", `SELECT count(*) FROM charger_connection_history WHERE charger_id=$1 AND connection_state='ONLINE' AND connection_sequence=7 AND observed_at='2026-12-21T06:00:00Z'`, quiet, 1},
			{"changed charger rows", `SELECT count(*) FROM charger_connection_history WHERE charger_id=$1`, changed, 1},
			{"quiet connector starting row", `SELECT count(*) FROM connector_status_history WHERE connector_id=$1 AND ocpp_connector_status='Available' AND observed_at='2026-12-21T06:00:00Z'`, quietPlug, 1},
			{"changed connector rows", `SELECT count(*) FROM connector_status_history WHERE connector_id=$1`, changedPlug, 1},
			{"connector with no status", `SELECT count(*) FROM connector_status_history WHERE connector_id=$1`, silentPlug, 0},
		} {
			var got int
			if err := tx.QueryRowContext(ctx, c.query, c.id).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("%s: %s = %d, want %d", stage, c.what, got, c.want)
			}
		}
	}
	applyPreCoWMigration(t, ctx, tx, "000111_analytics_base")
	check("up")
	body, err := migrationFiles.ReadFile("migrations/000111_analytics_base.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	mustSQL(t, ctx, tx, string(body))
	applyPreCoWMigration(t, ctx, tx, "000111_analytics_base")
	check("up again")
}
