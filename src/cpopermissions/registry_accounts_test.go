package cpopermissions

import (
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
)

// TestCustomerAccountPermissionDefaults pins the wallet, accounts and reports keys:
// Owner and Admin get them by default, Operator and Viewer do not (an Owner
// can still allow them per staff member through an override).
func TestCustomerAccountPermissionDefaults(t *testing.T) {
	for key, want := range map[string]string{WalletsAdjust: "wallets.adjust", CustomersBlock: "customers.block", ReportsDownload: "reports.download"} {
		if !Known(key) || key != want {
			t.Fatalf("%s is not a catalog key", want)
		}
		for role, allowed := range map[constants.CPORole]bool{
			constants.CPORoleOwner: true, constants.CPORoleAdmin: true, constants.CPORoleOperator: false, constants.CPORoleViewer: false,
		} {
			if got := RoleAllows(role, key); got != allowed {
				t.Fatalf("%s allows %s = %v, want %v", role, key, got, allowed)
			}
		}
		if effective := Effective(constants.CPORoleOperator, []string{key}, nil); !contains(effective, key) {
			t.Fatalf("an ALLOW override does not grant %s to an operator", key)
		}
	}
}

func contains(keys []string, key string) bool {
	for _, k := range keys {
		if k == key {
			return true
		}
	}
	return false
}
