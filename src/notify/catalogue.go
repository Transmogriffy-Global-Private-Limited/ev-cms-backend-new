package notify

import "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"

// Resource types used by CoW messages.
const (
	ResourceDriver      = "COW_DRIVER"
	ResourceDutySession = "COW_DRIVER_DUTY_SESSION"
	ResourceUnit        = "COW_UNIT"
	ResourceBooking     = "COW_BOOKING"
	// ResourceWalletAdjustment: an office wallet credit or correction.
	ResourceWalletAdjustment = "WALLET_ADJUSTMENT"
	// ResourceWalletRecharge: one wallet top-up.
	ResourceWalletRecharge = "WALLET_RECHARGE"
	// ResourceCustomer: the customer's own account.
	ResourceCustomer = "CUSTOMER"
	// ResourceChargingStart: one charge start the customer asked for.
	ResourceChargingStart = "CHARGING_START"
	// ResourceChargingSession: one charge.
	ResourceChargingSession = "CHARGING_SESSION"
	// ResourceWallet: the customer's wallet.
	ResourceWallet = "WALLET"
	// ResourceNews: one message a CPO wrote.
	ResourceNews = "CUSTOMER_NEWS"
)

// Message types in use today. Driver types go to that Driver's live stream;
// customer types (published with the customer's id) go to that customer's
// feed; every CoW type also reaches the CPO staff stream.
const (
	DriverDutyEnded         = "driver.duty_ended"
	DriverDutyEndingSoon    = "driver.duty_ending_soon"
	DriverAccountSuspended  = "driver.account_suspended"
	DriverAccountReinstated = "driver.account_reinstated"
	DriverUnitAssigned      = "driver.unit_assigned"
	DriverUnitUnassigned    = "driver.unit_unassigned"
	DriverUnitChanged       = "driver.unit_changed"
	DriverModeSwitchChanged = "driver.mode_switch_changed"
	DriverFixedSpotChanged  = "driver.fixed_spot_changed"
	DriverChargeReminder    = "driver.charge_reminder"
	DriverLocationReminder  = "driver.location_reminder"

	OfficeUnitReadingStale      = "cow.unit_reading_stale"
	OfficeDriverDutyChanged     = "cow.driver_duty_changed"
	OfficeDriverUnitModeChanged = "cow.driver_unit_mode_changed"
	OfficeDriverFixedSpot       = "cow.driver_fixed_spot_changed"

	// ROAMING van booking.
	DriverRoamingOffer          = "driver.roaming_offer"
	DriverRoamingOfferWithdrawn = "driver.roaming_offer_withdrawn"
	DriverBookingCancelled      = "driver.booking_cancelled"
	CustomerBookingAccepted     = "cow.booking_accepted"
	CustomerBookingDeclined     = "cow.booking_declined"
	CustomerBookingDriverCancel = "cow.booking_driver_cancelled"
	// CustomerBookingChanged: any other change of the customer's booking
	// (the app reads the booking again).
	CustomerBookingChanged = "cow.booking_changed"
	// CustomerBookingVanLocation: the accepted van's newest position.
	CustomerBookingVanLocation = "cow.booking_van_location"
	OfficeBookingOfferChanged  = "cow.booking_offer_changed"
	OfficeBookingAbandoned     = "cow.booking_abandoned"
	// Trip and close (3b).
	CustomerBookingArrived = "cow.booking_driver_arrived"
	CustomerBookingWaiting = "cow.booking_waiting"
	CustomerBookingClosed  = "cow.booking_closed"
	OfficeBookingProblem   = "cow.booking_problem"
	// Charging under a booking (3b Stop B).
	CustomerBookingCharging   = "cow.booking_charging_changed"
	DriverBookingClosed       = "driver.booking_closed"
	DriverChargeBeforeSession = "driver.charge_before_session"
	DriverChargeAfterSession  = "driver.charge_after_session"
	OfficeBookingFaultClosed  = "cow.booking_fault_closed"
	OfficeVanMovedEarly       = "cow.van_moved_early"
	// The charger of a booked van lost its connection before the van arrived.
	DriverBookingChargerOffline = "driver.booking_charger_offline"
	OfficeBookingChargerOffline = "cow.booking_charger_offline"
	// Office tools (3b Stop C).
	CustomerBookingOfficeCancelled = "cow.booking_office_cancelled"
	DriverBookingAssignment        = "driver.booking_assignment"
	// Wallet + accounts.
	CustomerWalletAdjusted   = "customer.wallet_adjusted"
	CustomerAccountUnblocked = "customer.account_unblocked"
	// CustomerTopUpArrived: a top-up the app never confirmed was found paid
	// and added to the wallet.
	CustomerTopUpArrived = "customer.top_up_arrived"
	// CustomerChargeNotStarted: a start ended without a charge.
	CustomerChargeNotStarted = "customer.charge_not_started"
	// CustomerExtraCharged and CustomerBookingExtraCharged: more money was
	// taken for an already billed charge or van booking, because the charger
	// sent its final reading late.
	CustomerExtraCharged        = "customer.extra_charged"
	CustomerBookingExtraCharged = "cow.booking_extra_charged"
	// CustomerChargeFinished: a charge ended the way someone meant it to.
	CustomerChargeFinished = "customer.charge_finished"
	// CustomerChargeStopped: a charge ended although the customer did not end
	// it (a charger problem, or the office).
	CustomerChargeStopped = "customer.charge_stopped"
	// CustomerLowBalance: a debit took the wallet below LowBalance.
	CustomerLowBalance = "customer.low_balance"
	// CustomerNews: a message the CPO wrote (src/broadcast).
	CustomerNews = "customer.news"
)

func fixed(title, body string) func(models.JSONB) (string, string) {
	return func(models.JSONB) (string, string) { return title, body }
}

func text(data models.JSONB, key string) string {
	if value, ok := data[key].(string); ok {
		return value
	}
	return ""
}

func dutyEndedText(data models.JSONB) (string, string) {
	switch text(data, "end_reason") {
	case "MAX_DURATION":
		return "Shift ended", "Your shift reached its time limit."
	case "SUSPENDED":
		return "Shift ended", "Your account was suspended. Open the app for details."
	case "COW_UNAVAILABLE":
		return "Shift ended", "Charger on Wheels is not available right now."
	case "ACCOUNT_INACTIVE":
		return "Shift ended", "Your account can't work right now. Open the app for details."
	default:
		return "Shift ended", "The office ended your shift. Open the app for details."
	}
}

// walletAdjustedText never names the amount (push copies carry no money);
// the wallet row shows it.
func walletAdjustedText(data models.JSONB) (string, string) {
	if text(data, "direction") == "DEBIT" {
		return "Wallet corrected", "The operator corrected your wallet balance. Open your wallet for details."
	}
	return "Money added to your wallet", "The operator added money to your wallet. Open your wallet for details."
}

// ReasonOffice and ReasonCharger say who ended a stopped charge.
const (
	ReasonOffice  = "office"
	ReasonCharger = "charger"
)

func chargeStoppedText(data models.JSONB) (string, string) {
	if text(data, "reason") == ReasonOffice {
		return "Charging stopped", "The operator ended your charge. You pay only for what was delivered. Open the app for your bill."
	}
	return "Charging stopped", "Your charge ended by itself. You pay only for what was delivered. If your car needs more, start again or use another charger."
}

// chargeNotStartedText says what happened, that nothing was taken and what to
// do next.
func chargeNotStartedText(data models.JSONB) (string, string) {
	const title, money = "Charging didn't start", " You were not charged, and any money held for it is free again."
	switch text(data, "reason") {
	case "start_refused":
		return title, "The charger refused to start." + money + " Try again, or use another connector."
	case "start_accepted_not_begun":
		return title, "No charge began in time." + money + " Plug in the cable fully, then start again."
	default:
		return title, "The charger did not respond." + money + " Try again, or use another charger."
	}
}

// extraChargedText is fixed: why more was taken, where the paper is and what
// to do when it looks wrong.
var extraChargedText = fixed("More was taken for your charge",
	"The charger sent its final reading late, and it was higher than your bill. The difference was taken from your wallet. The debit note comes by email and is in the app with your invoice. If it looks wrong, raise a dispute.")

func unitChangedText(data models.JSONB) (string, string) {
	switch text(data, "change") {
	case "ZONE_ASSIGNED":
		return "Van updated", "The office changed your van's zone or mode."
	case "ZONE_UNASSIGNED":
		return "Van updated", "The office took your van out of its zone."
	case "STATUS_CHANGED":
		if text(data, "status") == "MAINTENANCE" {
			return "Van in maintenance", "The office put your van in maintenance."
		}
		return "Van back in service", "Your van is back in service."
	case "RETIRED":
		return "Van retired", "The office retired your van. You no longer have a van."
	default:
		return "Van updated", "The office changed your van."
	}
}

var (
	driverPath   = []Part{PartDriverStream}
	officePath   = []Part{PartOfficeStream}
	roamingDrv   = []Part{PartVanBooking, PartDriverStream}
	roamingCust  = []Part{PartVanBooking, PartCustomerStream}
	roamingOffic = []Part{PartVanBooking, PartOfficeStream}
	customerPath = []Part{PartCustomerStream}
)

var catalogue = map[string]Kind{
	// Customer account and wallet.
	CustomerWalletAdjusted:   {Type: CustomerWalletAdjusted, ResourceType: ResourceWalletAdjustment, Audience: AudienceCustomer, Push: true, Parts: customerPath, Text: walletAdjustedText},
	CustomerAccountUnblocked: {Type: CustomerAccountUnblocked, ResourceType: ResourceCustomer, Audience: AudienceCustomer, Push: true, Parts: customerPath, Text: fixed("Account active again", "Your account is active again. You can sign in and charge.")},
	CustomerTopUpArrived:     {Type: CustomerTopUpArrived, ResourceType: ResourceWalletRecharge, Audience: AudienceCustomer, Push: true, Parts: customerPath, Text: fixed("Your top-up has arrived", "Your payment is confirmed and the money is in your wallet.")},
	CustomerChargeNotStarted: {Type: CustomerChargeNotStarted, ResourceType: ResourceChargingStart, Audience: AudienceCustomer, Push: true, Parts: customerPath, Text: chargeNotStartedText},
	CustomerExtraCharged:     {Type: CustomerExtraCharged, ResourceType: ResourceChargingSession, Audience: AudienceCustomer, Push: true, Parts: customerPath, Text: extraChargedText},
	CustomerChargeFinished:   {Type: CustomerChargeFinished, ResourceType: ResourceChargingSession, Audience: AudienceCustomer, Push: true, Topic: TopicChargeFinished, Parts: customerPath, Text: fixed("Charging finished", "Your charge has ended. Open the app for your bill.")},
	CustomerChargeStopped:    {Type: CustomerChargeStopped, ResourceType: ResourceChargingSession, Audience: AudienceCustomer, Push: true, Parts: customerPath, Text: chargeStoppedText},
	CustomerLowBalance:       {Type: CustomerLowBalance, ResourceType: ResourceWallet, Audience: AudienceCustomer, Push: true, Topic: TopicLowBalance, Parts: customerPath, Text: fixed("Low wallet balance", "Your wallet balance is low. Top up before your next charge.")},
	CustomerNews: {Type: CustomerNews, ResourceType: ResourceNews, Audience: AudienceCustomer, Push: true, Topic: TopicNews, Parts: customerPath,
		Text: func(data models.JSONB) (string, string) { return text(data, "title"), text(data, "line") }},

	// Driver, in use.
	DriverDutyEnded:         {Type: DriverDutyEnded, ResourceType: ResourceDutySession, Audience: AudienceDriver, Push: true, Parts: driverPath, Text: dutyEndedText},
	DriverDutyEndingSoon:    {Type: DriverDutyEndingSoon, ResourceType: ResourceDutySession, Audience: AudienceDriver, Push: true, Parts: driverPath, Text: fixed("Shift ends soon", "Your shift ends in 15 minutes.")},
	DriverAccountSuspended:  {Type: DriverAccountSuspended, ResourceType: ResourceDriver, Audience: AudienceDriver, Push: true, Parts: driverPath, Text: fixed("Account suspended", "The office suspended your account. Open the app for details.")},
	DriverAccountReinstated: {Type: DriverAccountReinstated, ResourceType: ResourceDriver, Audience: AudienceDriver, Push: true, Parts: driverPath, Text: fixed("Account reinstated", "You can work again.")},
	DriverUnitAssigned:      {Type: DriverUnitAssigned, ResourceType: ResourceUnit, Audience: AudienceDriver, Push: true, Topic: TopicDriverVan, Parts: driverPath, Text: fixed("Van assigned", "The office gave you a van.")},
	DriverUnitUnassigned:    {Type: DriverUnitUnassigned, ResourceType: ResourceUnit, Audience: AudienceDriver, Push: true, Topic: TopicDriverVan, Parts: driverPath, Text: fixed("Van taken off", "The office took your van off you.")},
	DriverUnitChanged:       {Type: DriverUnitChanged, ResourceType: ResourceUnit, Audience: AudienceDriver, Push: true, Topic: TopicDriverVan, Parts: driverPath, Text: unitChangedText},
	DriverModeSwitchChanged: {Type: DriverModeSwitchChanged, ResourceType: ResourceDriver, Audience: AudienceDriver, Parts: driverPath},
	DriverFixedSpotChanged:  {Type: DriverFixedSpotChanged, ResourceType: ResourceUnit, Audience: AudienceDriver, Parts: driverPath},
	DriverChargeReminder:    {Type: DriverChargeReminder, ResourceType: ResourceUnit, Audience: AudienceDriver, Push: true, Topic: TopicDriverReminders, Parts: driverPath, Text: fixed("Update your van charge", "No charge reading for 30 minutes. Please enter it now.")},
	DriverLocationReminder:  {Type: DriverLocationReminder, ResourceType: ResourceUnit, Audience: AudienceDriver, Push: true, Topic: TopicDriverReminders, Parts: driverPath, Text: fixed("Location missing", "No location for 30 minutes. Please turn location on.")},

	// Office, in use.
	OfficeUnitReadingStale:      {Type: OfficeUnitReadingStale, ResourceType: ResourceUnit, Audience: AudienceOffice, Parts: officePath},
	OfficeDriverDutyChanged:     {Type: OfficeDriverDutyChanged, ResourceType: ResourceDutySession, Audience: AudienceOffice, Parts: officePath},
	OfficeDriverUnitModeChanged: {Type: OfficeDriverUnitModeChanged, ResourceType: ResourceUnit, Audience: AudienceOffice, Parts: officePath},
	OfficeDriverFixedSpot:       {Type: OfficeDriverFixedSpot, ResourceType: ResourceUnit, Audience: AudienceOffice, Parts: officePath},

	// ROAMING van booking: every row needs PartVanBooking.
	"driver.roaming_offer":           {Type: "driver.roaming_offer", ResourceType: ResourceBooking, Audience: AudienceDriver, Push: true, Parts: roamingDrv, Text: fixed("New request", "A customer wants your van. Answer within 2 minutes.")},
	"driver.roaming_offer_withdrawn": {Type: "driver.roaming_offer_withdrawn", ResourceType: ResourceBooking, Audience: AudienceDriver, Push: true, Parts: roamingDrv, Text: fixed("Request withdrawn", "The request is no longer open.")},
	"driver.booking_cancelled":       {Type: "driver.booking_cancelled", ResourceType: ResourceBooking, Audience: AudienceDriver, Push: true, Parts: roamingDrv, Text: fixed("Booking cancelled", "The customer cancelled the booking.")},
	"driver.booking_assignment":      {Type: "driver.booking_assignment", ResourceType: ResourceBooking, Audience: AudienceDriver, Push: true, Parts: roamingDrv, Text: fixed("Booking changed", "The office changed a booking for you.")},
	"driver.booking_closed":          {Type: "driver.booking_closed", ResourceType: ResourceBooking, Audience: AudienceDriver, Parts: roamingDrv},
	"driver.van_charge_low":          {Type: "driver.van_charge_low", ResourceType: ResourceUnit, Audience: AudienceDriver, Push: true, Topic: TopicDriverReminders, Parts: roamingDrv, Text: fixed("Van charge low", "Your van charge is too low for new requests.")},
	"driver.location_off":            {Type: "driver.location_off", ResourceType: ResourceUnit, Audience: AudienceDriver, Push: true, Topic: TopicDriverReminders, Parts: roamingDrv, Text: fixed("Location off", "Turn location on to keep getting requests.")},
	"driver.charge_before_session":   {Type: "driver.charge_before_session", ResourceType: ResourceBooking, Audience: AudienceDriver, Push: true, Topic: TopicDriverReminders, Parts: roamingDrv, Text: fixed("Enter van charge", "Enter the van charge before charging.")},
	"driver.charge_after_session":    {Type: "driver.charge_after_session", ResourceType: ResourceBooking, Audience: AudienceDriver, Push: true, Topic: TopicDriverReminders, Parts: roamingDrv, Text: fixed("Enter van charge", "Enter the van charge after charging.")},

	DriverBookingChargerOffline: {Type: DriverBookingChargerOffline, ResourceType: ResourceBooking, Audience: AudienceDriver, Push: true, Parts: roamingDrv, Text: fixed("Van charger offline", "Your van's charger lost its connection. Check its power and internet now, or call the office.")},

	"cow.booking_accepted":         {Type: "cow.booking_accepted", ResourceType: ResourceBooking, Audience: AudienceCustomer, Push: true, Parts: roamingCust, Text: fixed("Driver on the way", "Your Driver accepted the booking.")},
	"cow.booking_declined":         {Type: "cow.booking_declined", ResourceType: ResourceBooking, Audience: AudienceCustomer, Push: true, Parts: roamingCust, Text: fixed("Driver unavailable", "The Driver could not take your booking.")},
	"cow.booking_driver_cancelled": {Type: "cow.booking_driver_cancelled", ResourceType: ResourceBooking, Audience: AudienceCustomer, Push: true, Parts: roamingCust, Text: fixed("Booking cancelled", "The Driver cancelled your booking.")},
	"cow.booking_driver_arrived":   {Type: "cow.booking_driver_arrived", ResourceType: ResourceBooking, Audience: AudienceCustomer, Push: true, Parts: roamingCust, Text: fixed("Driver arrived", "Your Driver has arrived.")},
	"cow.booking_waiting":          {Type: "cow.booking_waiting", ResourceType: ResourceBooking, Audience: AudienceCustomer, Push: true, Parts: roamingCust, Text: fixed("Driver waiting", "Your Driver is waiting for you.")},
	"cow.booking_charging_changed": {Type: "cow.booking_charging_changed", ResourceType: ResourceBooking, Audience: AudienceCustomer, Push: true, Parts: roamingCust, Text: fixed("Charging update", "Your charging status changed.")},
	"cow.booking_closed":           {Type: "cow.booking_closed", ResourceType: ResourceBooking, Audience: AudienceCustomer, Push: true, Parts: roamingCust, Text: fixed("Booking closed", "Your invoice is ready.")},
	"cow.booking_office_cancelled": {Type: "cow.booking_office_cancelled", ResourceType: ResourceBooking, Audience: AudienceCustomer, Push: true, Parts: roamingCust, Text: fixed("Booking cancelled", "The operator cancelled your booking.")},
	CustomerBookingExtraCharged:    {Type: CustomerBookingExtraCharged, ResourceType: ResourceBooking, Audience: AudienceCustomer, Push: true, Parts: roamingCust, Text: extraChargedText},
	CustomerBookingChanged:         {Type: CustomerBookingChanged, ResourceType: ResourceBooking, Audience: AudienceCustomer, Parts: roamingCust},
	CustomerBookingVanLocation:     {Type: CustomerBookingVanLocation, ResourceType: ResourceBooking, Audience: AudienceCustomer, Parts: roamingCust},
	"cow.booking_offer_changed":    {Type: "cow.booking_offer_changed", ResourceType: ResourceBooking, Audience: AudienceOffice, Parts: roamingOffic},
	"cow.booking_abandoned": {Type: "cow.booking_abandoned", ResourceType: ResourceBooking, Audience: AudienceOffice, Parts: roamingOffic,
		Office: &OfficeCopy{"Customer left without a van", "A customer looked for a van but did not book one.", "If this happens often, check that enough vans are on shift."}},
	"cow.booking_problem": {Type: "cow.booking_problem", ResourceType: ResourceBooking, Audience: AudienceOffice, Parts: roamingOffic,
		Office: &OfficeCopy{"Problem on a van booking", "A van booking could not go on as planned.", "Open the booking to see what happened, and call the Driver or the customer if needed."}},
	"cow.van_charge_low":  {Type: "cow.van_charge_low", ResourceType: ResourceUnit, Audience: AudienceOffice, Parts: roamingOffic},
	"cow.van_moved_early": {Type: "cow.van_moved_early", ResourceType: ResourceBooking, Audience: AudienceOffice, Parts: roamingOffic},
	"cow.booking_fault_closed": {Type: "cow.booking_fault_closed", ResourceType: ResourceBooking, Audience: AudienceOffice, Parts: roamingOffic,
		Office: &OfficeCopy{"Booking closed because of a fault", "The van's charger failed during a booking, so the booking was closed.", "Check the van's charger before its next booking."}},
	OfficeBookingChargerOffline: {Type: OfficeBookingChargerOffline, ResourceType: ResourceBooking, Audience: AudienceOffice, Parts: roamingOffic},
	"cow.maps_quota_high":       {Type: "cow.maps_quota_high", ResourceType: "COW_MAPS", Audience: AudienceOffice, Parts: roamingOffic},
}
