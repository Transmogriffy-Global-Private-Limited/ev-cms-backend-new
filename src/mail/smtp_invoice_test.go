package mail

import "testing"

func TestInvoiceFromNameUsesCPOIssuerAndKeepsTransportFallback(t *testing.T) {
	if got := visibleFromName("Sunrise Mobility", "Technical SMTP"); got != "Sunrise Mobility" {
		t.Fatalf("visible invoice sender = %q, want CPO issuer", got)
	}
	if got := visibleFromName("  ", "Technical SMTP"); got != "Technical SMTP" {
		t.Fatalf("blank issuer fallback = %q", got)
	}
}
