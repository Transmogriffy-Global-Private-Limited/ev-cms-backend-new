package config

import (
	"strings"
	"testing"
)

func validLinksForTest() FrontendLinks {
	return FrontendLinks{
		AdminLoginVerifyTemplate:         "https://cms.example/verify#challenge_id={challenge_id}",
		AdminPasswordResetTemplate:       "https://cms.example/reset#challenge_id={challenge_id}",
		CustomerLoginVerifyTemplate:      "https://app.example/verify#challenge_id={challenge_id}",
		CustomerSignupVerifyTemplate:     "https://app.example/signup#challenge_id={challenge_id}",
		CustomerPasswordResetTemplate:    "https://app.example/reset#challenge_id={challenge_id}",
		CPOOnboardingTemplate:            "https://cms.example/login#cpo_id={cpo_id}",
		CPOSupportTicketTemplate:         "https://cms.example/support/{ticket_id}",
		CPOCustomerSupportTicketTemplate: "https://cms.example/customer-support/{ticket_id}",
		CustomerSupportTicketTemplate:    "https://app.example/support/{ticket_id}",
		CPOSubscriptionURL:               "https://cms.example/subscription",
	}
}

// DRIVER_PASSWORD_RESET_URL_TEMPLATE is optional, but a set value must be a
// valid http(s) template carrying {challenge_id}.
func TestDriverPasswordResetTemplateIsOptionalButValidated(t *testing.T) {
	links := validLinksForTest()
	if err := links.Validate(); err != nil {
		t.Fatalf("empty driver reset template rejected: %v", err)
	}
	links.DriverPasswordResetTemplate = "https://driver.example/reset#challenge_id={challenge_id}"
	if err := links.Validate(); err != nil {
		t.Fatalf("valid driver reset template rejected: %v", err)
	}
	links.DriverPasswordResetTemplate = "https://driver.example/reset"
	if err := links.Validate(); err == nil || !strings.Contains(err.Error(), "DRIVER_PASSWORD_RESET_URL_TEMPLATE") {
		t.Fatalf("template without {challenge_id} = %v, want DRIVER_PASSWORD_RESET_URL_TEMPLATE error", err)
	}
}
