package constants

// Office wallet actions (migration 000110). An office credit only adds
// money; a correction adds or removes it.
const (
	WalletAdjustmentCreditOffice = "CREDIT_OFFICE"
	WalletAdjustmentCorrection   = "CORRECTION"
)

// The reasons that change a bill: they name the charge or van booking and get
// GST paper (migration 000114).
const (
	WalletReasonChargeRefund   = "CHARGE_REFUND"
	WalletReasonBillingMistake = "BILLING_MISTAKE"
)

// The GST paper of an office action (CHECK in 000114). TOO_LATE: money given
// back after the last day the law allows a credit note for that bill.
const (
	GSTPaperCreditNote = "CREDIT_NOTE"
	GSTPaperDebitNote  = "DEBIT_NOTE"
	GSTPaperTooLate    = "TOO_LATE"
)

// Kind of a wallet row made by an office action, as the wallet lists show it.
const (
	WalletRowKindOfficeCredit     = "OFFICE_CREDIT"
	WalletRowKindOfficeCorrection = "OFFICE_CORRECTION"
)

// WalletAdjustmentReasons lists every reason category (CHECK in 000110) in
// the order staff see them, with the label the customer and staff see.
var WalletAdjustmentReasons = []struct {
	Category string
	Label    string
}{
	{"GOODWILL", "Goodwill"},
	{WalletReasonChargeRefund, "Refund for a charge or booking"},
	{WalletReasonBillingMistake, "Billing mistake"},
	{WalletReasonPaidNotCredited, "Money paid but not credited"},
	{"RETURNED_OUTSIDE_APP", "Money returned outside the app"},
	{"WRITE_OFF", "Write off money owed"},
	{"OTHER", "Other"},
}

// WalletAdjustmentReasonLabel returns the label of a category ("" when the
// category is unknown).
func WalletAdjustmentReasonLabel(category string) string {
	for _, reason := range WalletAdjustmentReasons {
		if reason.Category == category {
			return reason.Label
		}
	}
	return ""
}

// WalletRowKind returns the wallet-list kind of an office action ("" for
// anything else).
func WalletRowKind(action string) string {
	switch action {
	case WalletAdjustmentCreditOffice:
		return WalletRowKindOfficeCredit
	case WalletAdjustmentCorrection:
		return WalletRowKindOfficeCorrection
	}
	return ""
}
