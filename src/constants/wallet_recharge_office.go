package constants

// Why money paid for a top-up was not added to the wallet by itself (CHECK in
// migration 000116). The office decides what happens next.
const (
	RechargeOfficeRefunded       = "REFUNDED"
	RechargeOfficePartlyRefunded = "PARTLY_REFUNDED"
	RechargeOfficeAmountMismatch = "AMOUNT_MISMATCH"
	RechargeOfficeAccountDeleted = "ACCOUNT_DELETED"
	RechargeOfficeCredited       = "OFFICE_CREDITED"
	// RechargeOfficeNotChecked: Razorpay could not be asked, so it is not
	// known whether the money was paid.
	RechargeOfficeNotChecked = "NOT_CHECKED"
)

// WalletReasonPaidNotCredited is the office credit for a top-up that was paid
// and never reached the wallet.
const WalletReasonPaidNotCredited = "PAID_NOT_CREDITED"
