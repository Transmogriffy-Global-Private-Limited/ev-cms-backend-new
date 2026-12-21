package constants

// Office wallet actions (migration 000110). An office credit only adds
// money; a correction adds or removes it.
const (
	WalletAdjustmentCreditOffice = "CREDIT_OFFICE"
	WalletAdjustmentCorrection   = "CORRECTION"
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
	{"CHARGE_REFUND", "Refund for a charge or booking"},
	{"BILLING_MISTAKE", "Billing mistake"},
	{"PAID_NOT_CREDITED", "Money paid but not credited"},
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
