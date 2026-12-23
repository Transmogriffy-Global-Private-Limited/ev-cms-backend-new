// Package homecpo sets up the platform owner's own company as a CPO at startup:
// the company, its admin, every module and a permanent subscription. It is
// switched off by default (HOME_CPO_SEED_ENABLED).
package homecpo

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpo"
)

const switchName = "HOME_CPO_SEED_ENABLED"

// settingByCode names the setting behind each CPO validation error.
var settingByCode = map[string]string{
	"invalid_slug":                 "HOME_CPO_SLUG",
	"invalid_business_name":        "HOME_CPO_BUSINESS_NAME",
	"invalid_company_type":         "HOME_CPO_COMPANY_TYPE",
	"invalid_address":              "HOME_CPO_ADDRESS",
	"invalid_city":                 "HOME_CPO_CITY",
	"invalid_state":                "HOME_CPO_STATE",
	"invalid_gstin":                "HOME_CPO_GSTIN",
	"invalid_gstin_state_mismatch": "HOME_CPO_GSTIN",
	"invalid_pincode":              "HOME_CPO_PINCODE",
	"invalid_admin_email":          "HOME_CPO_ADMIN_EMAIL",
	"invalid_admin_full_name":      "HOME_CPO_ADMIN_FULL_NAME",
}

// ValidateSettings refuses a switched-on seed whose settings are missing or
// wrong, naming the setting and never its value. Startup calls it before it
// touches the database.
func ValidateSettings(cfg config.Config) error {
	home := cfg.HomeCPO
	if !home.Enabled {
		return nil
	}
	for _, setting := range []struct{ name, value string }{
		{"HOME_CPO_BUSINESS_NAME", home.BusinessName},
		{"HOME_CPO_COMPANY_TYPE", home.CompanyType},
		{"HOME_CPO_SLUG", home.Slug},
		{"HOME_CPO_GSTIN", home.GSTIN},
		{"HOME_CPO_ADDRESS", home.Address},
		{"HOME_CPO_CITY", home.City},
		{"HOME_CPO_STATE", home.State},
		{"HOME_CPO_PINCODE", home.Pincode},
		{"HOME_CPO_ADMIN_EMAIL", home.AdminEmail},
		{"HOME_CPO_ADMIN_FULL_NAME", home.AdminFullName},
	} {
		if strings.TrimSpace(setting.value) == "" {
			return fmt.Errorf("%s is required when %s is true", setting.name, switchName)
		}
	}
	if strings.EqualFold(home.AdminEmail, cfg.Superadmin.Email) {
		// One email is one login identity, so both roles would share a password.
		return errors.New("HOME_CPO_ADMIN_EMAIL must differ from SUPERADMIN_EMAIL")
	}
	if err := cpo.ValidateCreateRequest(createRequest(home)); err != nil {
		var apiErr *auth.APIError
		if errors.As(err, &apiErr) {
			if name, known := settingByCode[apiErr.Code]; known {
				return fmt.Errorf("%s is not valid: %s", name, apiErr.Message)
			}
		}
		return fmt.Errorf("home CPO settings are not valid: %w", err)
	}
	return nil
}

func createRequest(home config.HomeCPO) cpo.CreateRequest {
	return cpo.CreateRequest{
		Slug: home.Slug, BusinessName: home.BusinessName,
		CompanyType: constants.CPOCompanyType(home.CompanyType),
		GSTIN:       home.GSTIN, Address: home.Address, City: home.City,
		State: constants.IndianState(home.State), Pincode: home.Pincode,
		Admin: cpo.InitialAdminRequest{Email: home.AdminEmail, FullName: home.AdminFullName},
	}
}
