package cpo

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halclient"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/gin-gonic/gin"
)

func TestChargerSerialCharacters(t *testing.T) {
	tests := map[string]bool{
		"SN-001": true, "ABC_12.3:4#5(6)": true, "!~": true,
		"SN 001": false, "SN/001": false, "SN\t1": false, "SN\u00a01": false, "SN–001": false, "क्रम1": false, "SN\x7f": false,
	}
	for serial, want := range tests {
		create := validateCreateChargerRequest(CreateChargerRequest{SerialNumber: serial, UsageScope: "ANY", Connectors: []CreateConnectorRequest{{ConnectorNumber: 1, ConnectorType: "CCS2"}}})
		update := validateUpdateChargerRequest(UpdateChargerRequest{SerialNumber: &serial})
		for name, err := range map[string]error{"create": create, "update": update} {
			var apiErr *auth.APIError
			if want && err != nil {
				t.Errorf("%s %q refused: %v", name, serial, err)
			}
			if !want && (!errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "invalid_serial_number" || apiErr.Message != chargerSerialCharactersMessage) {
				t.Errorf("%s %q = %v, want invalid_serial_number", name, serial, err)
			}
		}
	}
	// Spaces around a pasted serial are still only trimmed.
	padded := " SN-001\n"
	if err := validateUpdateChargerRequest(normalizeUpdateChargerRequest(UpdateChargerRequest{SerialNumber: &padded})); err != nil {
		t.Errorf("padded serial refused: %v", err)
	}
}

func TestEditedSerialReachesTheChargerLayerWithPostgreSQL(t *testing.T) {
	f := newOperationRecoveryFixture(t)
	var mu sync.Mutex
	var got []halclient.ChargerMapping
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var mapping halclient.ChargerMapping
		if err := json.NewDecoder(r.Body).Decode(&mapping); err != nil || r.Method != http.MethodPut {
			t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
		}
		mu.Lock()
		defer mu.Unlock()
		got = append(got, mapping)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	f.service.halOperations = halops.New(f.database, config.HAL{BaseURL: server.URL, CMSBearerToken: "test", RequestTimeout: time.Second})

	edit := func(request UpdateChargerRequest) error {
		t.Helper()
		body := new(bytes.Buffer)
		writer := multipart.NewWriter(body)
		raw, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(writer.WriteField("data", string(raw)), writer.Close()); err != nil {
			t.Fatal(err)
		}
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodPatch, "/cpo/chargers/r1t001", body)
		ctx.Request.Header.Set("Content-Type", writer.FormDataContentType())
		_, err = f.service.UpdateCharger(ctx, f.principal, "r1t001")
		return err
	}
	calls := func(want int, serial string) {
		t.Helper()
		if len(got) != want || (want > 0 && (got[want-1].ExpectedSerial != serial || got[want-1].ChargerOCPPIdentity != f.identity || !got[want-1].Enabled || len(got[want-1].Connectors) != 1)) {
			t.Fatalf("charger layer heard %+v, want %d calls, last serial %q", got, want, serial)
		}
	}
	serial, model, bad := "SN-NEW-1", "Model B", "SN NEW 2"
	if err := edit(UpdateChargerRequest{SerialNumber: &serial}); err != nil {
		t.Fatal(err)
	}
	calls(1, serial)
	// The portal sends the serial with every edit: an unchanged one is not sent on.
	if err := edit(UpdateChargerRequest{SerialNumber: &serial, Model: &model}); err != nil {
		t.Fatal(err)
	}
	calls(1, serial)
	if err := edit(UpdateChargerRequest{SerialNumber: &bad}); err == nil {
		t.Fatal("a serial with spaces was accepted")
	}
	calls(1, serial)
	// The edit is kept when the charger layer fails, and stays marked for a retry.
	status, serial = http.StatusServiceUnavailable, "SN-NEW-3"
	if err := edit(UpdateChargerRequest{SerialNumber: &serial}); err != nil {
		t.Fatal(err)
	}
	calls(2, serial)
	var charger models.Charger
	var mapping models.HALChargerMapping
	if err := errors.Join(f.database.First(&charger, "id = ?", f.charger).Error, f.database.First(&mapping, "cms_charger_id = ?", f.charger).Error); err != nil {
		t.Fatal(err)
	}
	if charger.SerialNumber != serial || mapping.SyncState != "RECONCILIATION_REQUIRED" {
		t.Fatalf("serial %q, sync %q", charger.SerialNumber, mapping.SyncState)
	}
}
