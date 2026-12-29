package customerauth

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"gorm.io/gorm"
)

// The status recorder (migration 000107) saves every real change of a
// charger's connection and a connector's OCPP status in the same transaction
// that advances the current-status row, and nothing else.
func TestChargerStatusHistoryRecordsRealChangesWithPostgreSQL(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer sqlDB.Close()
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	fixture := newChargingAdmissionFixture(t, gormDB)
	other := newChargingAdmissionFixture(t, gormDB)
	service, err := NewService(gormDB, config.Auth{}, false, nil, nil)
	if err != nil {
		t.Fatalf("create customer service: %v", err)
	}
	recordedAt := time.Date(2026, time.December, 21, 6, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return recordedAt }
	base := time.Date(2026, time.December, 21, 5, 0, 0, 0, time.UTC)

	connection := func(state string, generation, sequence int64, minute int) models.JSONB {
		return models.JSONB{
			"cpo_id":                fixture.cpo.ID.String(),
			"cms_charger_id":        fixture.charger.ID.String(),
			"charger_ocpp_identity": fixture.charger.OCPPIdentity,
			"connection_state":      state,
			"connection_generation": float64(generation),
			"connection_sequence":   float64(sequence),
			"observed_at":           base.Add(time.Duration(minute) * time.Minute).Format(time.RFC3339Nano),
		}
	}
	status := func(value string, sequence int64, minute int) models.JSONB {
		return models.JSONB{
			"cpo_id":                    fixture.cpo.ID.String(),
			"cms_charger_id":            fixture.charger.ID.String(),
			"cms_connector_id":          fixture.connector.ID.String(),
			"charger_ocpp_identity":     fixture.charger.OCPPIdentity,
			"ocpp_connector_number":     float64(fixture.connector.ConnectorNumber),
			"ocpp_connector_status":     value,
			"connector_status_sequence": float64(sequence),
			"observed_at":               base.Add(time.Duration(minute) * time.Minute).Format(time.RFC3339Nano),
		}
	}
	apply := func(name string, fn func(*gorm.DB, models.JSONB) error, fact models.JSONB) {
		t.Helper()
		if err := gormDB.Transaction(func(tx *gorm.DB) error { return fn(tx, fact) }); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}

	// Connection: first report, repeat, change, stale, replay, HAL restart.
	apply("first online", service.applyConnectionFact, connection("ONLINE", 1, 1, 0))
	apply("online again", service.applyConnectionFact, connection("ONLINE", 1, 2, 5))
	apply("offline", service.applyConnectionFact, connection("OFFLINE", 1, 3, 10))
	apply("stale online", service.applyConnectionFact, connection("ONLINE", 1, 2, 11))
	apply("replayed offline", service.applyConnectionFact, connection("OFFLINE", 1, 3, 10))
	apply("unknown after HAL restart", service.applyConnectionFact, connection("UNKNOWN", 2, 4, 20))
	apply("online after reconnect", service.applyConnectionFact, connection("ONLINE", 2, 5, 25))

	var connections []models.ChargerConnectionHistory
	if err := gormDB.Where("charger_id = ?", fixture.charger.ID).Order("connection_sequence").Find(&connections).Error; err != nil {
		t.Fatalf("load connection history: %v", err)
	}
	wantStates := []struct {
		state    string
		sequence int64
		minute   int
	}{{"ONLINE", 1, 0}, {"OFFLINE", 3, 10}, {"UNKNOWN", 4, 20}, {"ONLINE", 5, 25}}
	if len(connections) != len(wantStates) {
		t.Fatalf("connection history=%#v", connections)
	}
	for i, want := range wantStates {
		got := connections[i]
		if got.ConnectionState != want.state || got.ConnectionSequence != want.sequence || got.CPOID != fixture.cpo.ID ||
			!got.ObservedAt.Equal(base.Add(time.Duration(want.minute)*time.Minute)) || !got.RecordedAt.Equal(recordedAt) {
			t.Fatalf("connection history[%d]=%#v want %+v", i, got, want)
		}
	}
	var runtime models.HALChargerRuntime
	if err := gormDB.First(&runtime, "cms_charger_id = ?", fixture.charger.ID).Error; err != nil || runtime.ConnectionSequence != 5 || runtime.ConnectionState != "ONLINE" {
		t.Fatalf("runtime=%#v err=%v", runtime, err)
	}

	// The newest connection won: marked, also when the end of the older one was
	// never reported. A repeat without the mark still stores nothing.
	replacement := func(state string, sequence int64, mark any) models.JSONB {
		fact := connection(state, 3, sequence, 26)
		fact["replaced_open_connection"] = mark
		return fact
	}
	apply("replaced", service.applyConnectionFact, replacement("ONLINE", 6, true))
	apply("replaced, replayed", service.applyConnectionFact, replacement("ONLINE", 6, true))
	apply("not replaced", service.applyConnectionFact, replacement("ONLINE", 7, false))
	var marked []int64
	if err := gormDB.Raw(`SELECT connection_sequence FROM charger_connection_history WHERE charger_id = ? AND (replaced_open_connection OR connection_sequence > 5)`, fixture.charger.ID).Scan(&marked).Error; err != nil || len(marked) != 1 || marked[0] != 6 {
		t.Fatalf("marked rows=%v err=%v", marked, err)
	}
	for _, bad := range []models.JSONB{replacement("OFFLINE", 8, true), replacement("ONLINE", 8, "yes")} {
		if err := gormDB.Transaction(func(tx *gorm.DB) error { return service.applyConnectionFact(tx, bad) }); err == nil {
			t.Fatalf("fact %v was applied", bad)
		}
	}

	// Connector: first report, change, repeat, stale, replay.
	apply("available", service.applyConnectorFact, status("Available", 1, 0))
	apply("charging", service.applyConnectorFact, status("Charging", 2, 3))
	apply("charging again", service.applyConnectorFact, status("Charging", 3, 4))
	apply("stale available", service.applyConnectorFact, status("Available", 1, 5))
	apply("faulted", service.applyConnectorFact, status("Faulted", 4, 6))
	apply("replayed faulted", service.applyConnectorFact, status("Faulted", 4, 6))

	var statuses []models.ConnectorStatusHistory
	if err := gormDB.Where("connector_id = ?", fixture.connector.ID).Order("status_sequence").Find(&statuses).Error; err != nil {
		t.Fatalf("load connector history: %v", err)
	}
	wantStatuses := []struct {
		status   string
		sequence int64
	}{{"Available", 1}, {"Charging", 2}, {"Faulted", 4}}
	if len(statuses) != len(wantStatuses) {
		t.Fatalf("connector history=%#v", statuses)
	}
	for i, want := range wantStatuses {
		got := statuses[i]
		if got.OCPPConnectorStatus != want.status || got.StatusSequence != want.sequence || got.ChargerID != fixture.charger.ID || got.CPOID != fixture.cpo.ID {
			t.Fatalf("connector history[%d]=%#v want %+v", i, got, want)
		}
	}

	// A fact naming another CPO's charger is refused as before and records nothing.
	foreign := connection("OFFLINE", 2, 6, 30)
	foreign["cpo_id"] = other.cpo.ID.String()
	if err := gormDB.Transaction(func(tx *gorm.DB) error { return service.applyConnectionFact(tx, foreign) }); err == nil {
		t.Fatal("fact for another CPO's charger was applied")
	}
	var otherRows int64
	if err := gormDB.Model(&models.ChargerConnectionHistory{}).Where("cpo_id = ?", other.cpo.ID).Count(&otherRows).Error; err != nil || otherRows != 0 {
		t.Fatalf("other CPO history rows=%d err=%v", otherRows, err)
	}

	// A history row must name a charger and connector of its own CPO.
	if err := gormDB.Create(&models.ChargerConnectionHistory{CPOID: other.cpo.ID, ChargerID: fixture.charger.ID, ConnectionState: "ONLINE", ConnectionSequence: 99, ObservedAt: base, RecordedAt: base}).Error; err == nil {
		t.Fatal("history row for another CPO's charger was stored")
	}
	if err := gormDB.Create(&models.ConnectorStatusHistory{CPOID: fixture.cpo.ID, ChargerID: other.charger.ID, ConnectorID: fixture.connector.ID, OCPPConnectorStatus: "Available", StatusSequence: 99, ObservedAt: base, RecordedAt: base}).Error; err == nil {
		t.Fatal("history row naming a connector under another charger was stored")
	}

	// Deleting the charger (same order as the CPO charger delete) takes its
	// history with it instead of blocking the delete.
	if err := gormDB.Transaction(func(tx *gorm.DB) error {
		for _, statement := range []string{
			"DELETE FROM hal_connector_runtime WHERE cms_charger_id = ?",
			"DELETE FROM hal_charger_runtime WHERE cms_charger_id = ?",
			"DELETE FROM hal_charger_mappings WHERE cms_charger_id = ?",
			"DELETE FROM connectors WHERE charger_id = ?",
			"DELETE FROM chargers WHERE id = ?",
		} {
			if err := tx.Exec(statement, fixture.charger.ID).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("delete charger with history: %v", err)
	}
	var left int64
	if err := gormDB.Raw("SELECT (SELECT count(*) FROM charger_connection_history WHERE charger_id = ?) + (SELECT count(*) FROM connector_status_history WHERE charger_id = ?)", fixture.charger.ID, fixture.charger.ID).Scan(&left).Error; err != nil || left != 0 {
		t.Fatalf("history rows left after delete=%d err=%v", left, err)
	}
}
