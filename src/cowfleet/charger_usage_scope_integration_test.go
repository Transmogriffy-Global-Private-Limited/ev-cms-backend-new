package cowfleet

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpo"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func usageScopeCPOService(t *testing.T, f *fixture) *cpo.Service {
	t.Helper()
	box, err := security.NewSecretBox("cowfleet-usage-test", []byte(strings.Repeat("m", 32)))
	if err != nil {
		t.Fatal(err)
	}
	return cpo.NewService(f.database, cmsmail.NewOutbox(box), false, "dummy.connection.url")
}

// chargerForm runs the CPO charger register or edit call the way the HTTP
// route does: a multipart form with the JSON request in "data".
func chargerForm(t *testing.T, method string, request any) *gin.Context {
	t.Helper()
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("data", string(raw)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	httpRequest := httptest.NewRequest(method, "/cpo/chargers", body)
	httpRequest.Header.Set("Content-Type", writer.FormDataContentType())
	ginCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ginCtx.Request = httpRequest
	return ginCtx
}

func registerCharger(t *testing.T, service *cpo.Service, owner auth.Principal, hubID *uuid.UUID, scope string) (cpo.ChargerResponse, error) {
	t.Helper()
	return service.CreateCharger(chargerForm(t, http.MethodPost, cpo.CreateChargerRequest{
		HubID: hubID, SerialNumber: "SN-" + strings.ToUpper(uuid.NewString()[:8]), MaxPowerKW: 30, UsageScope: scope,
		Connectors: []cpo.CreateConnectorRequest{{ConnectorNumber: 1, ConnectorType: "CCS2"}},
	}), owner)
}

func editUsageScope(t *testing.T, service *cpo.Service, owner auth.Principal, publicID, scope string) (cpo.ChargerResponse, error) {
	t.Helper()
	return service.UpdateCharger(chargerForm(t, http.MethodPatch, cpo.UpdateChargerRequest{UsageScope: &scope}), owner, publicID)
}

func TestChargerUsageScopePostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	service := usageScopeCPOService(t, f)
	hub := f.hub(tn.cpo.ID)

	// Register: default ANY, explicit tags, bad values, COW_ONLY on a hub.
	anyCharger := must(registerCharger(t, service, tn.owner, nil, ""))(t)
	if anyCharger.UsageScope != "ANY" || anyCharger.DeploymentMode != "FIXED" {
		t.Fatalf("default register = %q/%q, want ANY/FIXED", anyCharger.UsageScope, anyCharger.DeploymentMode)
	}
	cowOnly := must(registerCharger(t, service, tn.owner, nil, " cow_only "))(t)
	if cowOnly.UsageScope != "COW_ONLY" {
		t.Fatalf("cow_only register = %q", cowOnly.UsageScope)
	}
	hubOnly := must(registerCharger(t, service, tn.owner, &hub, "HUB_ONLY"))(t)
	if hubOnly.UsageScope != "HUB_ONLY" || hubOnly.HubID == nil {
		t.Fatalf("hub_only register = %+v", hubOnly.ChargerView)
	}
	_, err := registerCharger(t, service, tn.owner, nil, "VAN")
	wantCode(t, err, "invalid_usage_scope")
	_, err = registerCharger(t, service, tn.owner, &hub, "COW_ONLY")
	wantCode(t, err, "charger_cow_only")

	// COW_ONLY never reaches a hub or the customer network.
	_, err = service.AssignChargerToHub(ctx, tn.owner, hub, cowOnly.ID)
	wantCode(t, err, "charger_cow_only")
	hubName := "Hub with a van charger"
	lat, lon := 22.57, 88.36
	_, err = service.CreateHub(ctx, tn.owner, cpo.CreateHubRequest{Name: hubName, Address: "2 Hub Road", State: "West Bengal", Latitude: &lat, Longitude: &lon, ChargerIDs: []uuid.UUID{cowOnly.ID}})
	wantCode(t, err, "charger_cow_only")
	if err := f.database.Exec(`UPDATE chargers SET hub_id = ? WHERE id = ?`, hub, cowOnly.ID).Error; err == nil {
		t.Fatal("database let a COW_ONLY charger onto a hub")
	}
	if err := f.database.Exec(`UPDATE chargers SET customer_visibility = true WHERE id = ?`, cowOnly.ID).Error; err == nil {
		t.Fatal("database let a COW_ONLY charger become customer-visible")
	}

	// Only COW_ONLY chargers are offered by ListPairableChargers; HUB_ONLY
	// cannot be paired while ANY and COW_ONLY can.
	page := must(f.service.ListPairableChargers(ctx, tn.owner, "", 100, ""))(t)
	offered := map[uuid.UUID]string{}
	for _, item := range page.Items {
		offered[item.ID] = item.UsageScope
	}
	if _, ok := offered[hubOnly.ID]; ok {
		t.Fatal("HUB_ONLY charger offered for pairing")
	}
	if _, ok := offered[anyCharger.ID]; ok {
		t.Fatal("ANY charger offered in pairable-chargers; expected COW_ONLY only")
	}
	if offered[cowOnly.ID] != "COW_ONLY" {
		t.Fatalf("pairable chargers = %v", offered)
	}
	must(service.UnassignChargerFromHub(ctx, tn.owner, hub, hubOnly.ID))(t)
	vehicle := f.vehicle(tn, "WB"+strings.ToUpper(randomPublicID()))
	_, err = f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: "COW-HO", VehicleID: &vehicle.ID, ChargerID: &hubOnly.ID, BatteryCapacityKWH: ptr(60.0)})
	wantCode(t, err, "charger_hub_only")
	if err := f.database.Exec(`UPDATE chargers SET deployment_mode = 'MOBILE' WHERE id = ?`, hubOnly.ID).Error; err == nil {
		t.Fatal("database let a HUB_ONLY charger become MOBILE")
	}
	unit := must(f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: "COW-CO", VehicleID: &vehicle.ID, ChargerID: &cowOnly.ID, BatteryCapacityKWH: ptr(60.0)}))(t)
	if unit.Charger.UsageScope != "COW_ONLY" || unit.Charger.DeploymentMode != DeploymentMobile {
		t.Fatalf("unit charger = %+v", unit.Charger)
	}

	// Edit: the tag must fit where the charger is now.
	_, err = editUsageScope(t, service, tn.owner, cowOnly.ChargerID, "HUB_ONLY")
	wantCode(t, err, "charger_in_cow_unit")
	onHub := must(registerCharger(t, service, tn.owner, &hub, ""))(t)
	_, err = editUsageScope(t, service, tn.owner, onHub.ChargerID, "COW_ONLY")
	wantCode(t, err, "charger_on_hub")
	_, err = editUsageScope(t, service, tn.owner, onHub.ChargerID, "LATER")
	wantCode(t, err, "invalid_usage_scope")
	edited := must(editUsageScope(t, service, tn.owner, onHub.ChargerID, "HUB_ONLY"))(t)
	if edited.UsageScope != "HUB_ONLY" {
		t.Fatalf("edited scope = %q", edited.UsageScope)
	}
	freed := must(editUsageScope(t, service, tn.owner, anyCharger.ChargerID, "COW_ONLY"))(t)
	if freed.UsageScope != "COW_ONLY" {
		t.Fatalf("hubless ANY -> COW_ONLY = %q", freed.UsageScope)
	}
	back := must(editUsageScope(t, service, tn.owner, anyCharger.ChargerID, "any"))(t)
	if back.UsageScope != "ANY" {
		t.Fatalf("COW_ONLY -> ANY = %q", back.UsageScope)
	}
	must(service.AssignChargerToHub(ctx, tn.owner, hub, anyCharger.ID))(t)

	// Retiring the Unit returns the COW_ONLY charger to FIXED and hubless; it
	// keeps its tag and still cannot reach a hub.
	must(f.service.RetireUnit(ctx, tn.owner, unit.ID, StatusRequest{ExpectedVersion: &unit.Version, Reason: "Van sold"}))(t)
	if mode := deploymentMode(t, f.database, cowOnly.ID); mode != DeploymentFixed {
		t.Fatalf("retired unit charger mode = %s", mode)
	}
	_, err = service.AssignChargerToHub(ctx, tn.owner, hub, cowOnly.ID)
	wantCode(t, err, "charger_cow_only")
}

func TestChargerUsageScopeMigrationDownGuardPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	charger := f.charger(tn.cpo.ID)
	if err := f.database.Exec(`UPDATE chargers SET usage_scope = 'COW_ONLY' WHERE id = ?`, charger).Error; err != nil {
		t.Fatal(err)
	}
	down, err := os.ReadFile("../../db/migrations/000092_charger_usage_scope.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx := f.database.Begin()
	defer tx.Rollback()
	downErr := tx.Exec(string(down)).Error
	if downErr == nil || !strings.Contains(downErr.Error(), "000092 down refused") {
		t.Fatalf("down with tagged chargers = %v, want refusal", downErr)
	}
	if err := f.database.Exec(`UPDATE chargers SET usage_scope = 'BOTH' WHERE id = ?`, charger).Error; err == nil {
		t.Fatal("database accepted an unknown usage scope")
	}
}
