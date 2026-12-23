package homecpo

import (
	"strings"
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
)

func validHome() config.HomeCPO {
	return config.HomeCPO{
		Enabled: true, BusinessName: "Home Charging Co", CompanyType: "COMPANY", Slug: "home-charging",
		GSTIN: "19ABCDE1234F1ZX", Address: "1 Test Road, Ward 2", City: "Kolkata", State: "West Bengal",
		Pincode: "700001", AdminEmail: "home-admin@example.test", AdminFullName: "Home Admin",
	}
}

func TestValidateSettings(t *testing.T) {
	check := func(change func(*config.HomeCPO)) error {
		cfg := config.Config{Superadmin: config.Superadmin{Email: "owner@example.test"}, HomeCPO: validHome()}
		change(&cfg.HomeCPO)
		return ValidateSettings(cfg)
	}
	if err := check(func(*config.HomeCPO) {}); err != nil {
		t.Fatalf("complete settings refused: %v", err)
	}
	if err := check(func(home *config.HomeCPO) { *home = config.HomeCPO{} }); err != nil {
		t.Fatalf("a switched-off seed must need no settings: %v", err)
	}
	for name, test := range map[string]struct {
		setting string
		change  func(*config.HomeCPO)
	}{
		"no name":            {"HOME_CPO_BUSINESS_NAME", func(h *config.HomeCPO) { h.BusinessName = " " }},
		"no company type":    {"HOME_CPO_COMPANY_TYPE", func(h *config.HomeCPO) { h.CompanyType = "" }},
		"wrong company type": {"HOME_CPO_COMPANY_TYPE", func(h *config.HomeCPO) { h.CompanyType = "TRUST" }},
		"no slug":            {"HOME_CPO_SLUG", func(h *config.HomeCPO) { h.Slug = "" }},
		"wrong slug":         {"HOME_CPO_SLUG", func(h *config.HomeCPO) { h.Slug = "home charging" }},
		"no GSTIN":           {"HOME_CPO_GSTIN", func(h *config.HomeCPO) { h.GSTIN = "" }},
		"wrong GSTIN":        {"HOME_CPO_GSTIN", func(h *config.HomeCPO) { h.GSTIN = "19ABCDE1234F1ZZ" }},
		"GSTIN other state":  {"HOME_CPO_GSTIN", func(h *config.HomeCPO) { h.State = "Maharashtra" }},
		"no address":         {"HOME_CPO_ADDRESS", func(h *config.HomeCPO) { h.Address = "" }},
		"no city":            {"HOME_CPO_CITY", func(h *config.HomeCPO) { h.City = "" }},
		"no state":           {"HOME_CPO_STATE", func(h *config.HomeCPO) { h.State = "" }},
		"wrong state":        {"HOME_CPO_STATE", func(h *config.HomeCPO) { h.State = "Bengal" }},
		"no pincode":         {"HOME_CPO_PINCODE", func(h *config.HomeCPO) { h.Pincode = "" }},
		"wrong pincode":      {"HOME_CPO_PINCODE", func(h *config.HomeCPO) { h.Pincode = "012345" }},
		"no admin email":     {"HOME_CPO_ADMIN_EMAIL", func(h *config.HomeCPO) { h.AdminEmail = "" }},
		"wrong admin email":  {"HOME_CPO_ADMIN_EMAIL", func(h *config.HomeCPO) { h.AdminEmail = "home-admin" }},
		"same as SuperAdmin": {"HOME_CPO_ADMIN_EMAIL", func(h *config.HomeCPO) { h.AdminEmail = "Owner@example.test" }},
		"no admin name":      {"HOME_CPO_ADMIN_FULL_NAME", func(h *config.HomeCPO) { h.AdminFullName = "" }},
	} {
		t.Run(name, func(t *testing.T) {
			err := check(test.change)
			if err == nil || !strings.Contains(err.Error(), test.setting) {
				t.Fatalf("error = %v, want one naming %s", err, test.setting)
			}
			if strings.Contains(err.Error(), "19ABCDE1234") {
				t.Fatal("the error repeats a setting's value")
			}
		})
	}
}
