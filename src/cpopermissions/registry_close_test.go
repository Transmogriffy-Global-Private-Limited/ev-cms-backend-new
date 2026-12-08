package cpopermissions

import (
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
)

// TestChargingSessionsCloseDefaults pins the stuck-session close permission
// (ADR 0018 rule 21): a known catalog key granted by default to owners,
// admins and operators, never to viewers.
func TestChargingSessionsCloseDefaults(t *testing.T) {
	if !Known(ChargingSessionsClose) || ChargingSessionsClose != "charging_sessions.close" {
		t.Fatalf("charging_sessions.close is not a catalog key")
	}
	for role, want := range map[constants.CPORole]bool{
		constants.CPORoleOwner: true, constants.CPORoleAdmin: true, constants.CPORoleOperator: true, constants.CPORoleViewer: false,
	} {
		if got := RoleAllows(role, ChargingSessionsClose); got != want {
			t.Fatalf("%s allows charging_sessions.close = %v, want %v", role, got, want)
		}
	}
}
