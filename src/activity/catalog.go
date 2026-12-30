package activity

import (
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
)

// Areas an action belongs to, for the filter and the icon on the page.
const (
	AreaHubs      = "HUBS_AND_CHARGERS"
	AreaPrices    = "PRICES"
	AreaCustomers = "CUSTOMERS"
	AreaCharges   = "CHARGES"
	AreaVans      = "VANS"
	AreaDrivers   = "DRIVERS"
	AreaBookings  = "VAN_BOOKINGS"
	AreaStaff     = "STAFF"
	AreaSupport   = "SUPPORT"
	AreaSettings  = "SETTINGS"
	AreaReports   = "REPORTS"
	AreaSignIns   = "SIGN_INS"
	AreaPlatform  = "PLATFORM"
	AreaOther     = "OTHER"
)

// Areas lists every area in page order.
var Areas = []string{AreaHubs, AreaPrices, AreaCustomers, AreaCharges, AreaVans, AreaDrivers, AreaBookings, AreaStaff, AreaSupport,
	AreaSettings, AreaReports, AreaSignIns, AreaPlatform, AreaOther}

// action is one audit action in the log: its area, what it is about (a key of
// the row's details, or entityKey) and the words after the person's name.
type action struct {
	area        string
	subjectType string
	subjectKey  string
	text        func(row facts) string
}

func say(words string) func(facts) string { return func(facts) string { return words } }

// hidden actions never show: each repeats another row of the same change.
var hidden = []string{"COW_DRIVER_ACCOUNT_CREATED", "COW_DRIVER_ACCOUNT_UPDATED"}

// ownActions are the customer's and the Driver's own.
// Their rows have no user_id, so the log never reads them; they are listed so
// that the test can tell them from an action somebody forgot.
var ownActions = []string{
	"CUSTOMER_LOGIN_SUCCEEDED", "CUSTOMER_LOGOUT", "CUSTOMER_LOGOUT_ALL", "CUSTOMER_SESSION_REVOKED", "CUSTOMER_PASSWORD_RESET", "CUSTOMER_PASSWORD_CHANGED",
	"CUSTOMER_PROFILE_UPDATED", "CUSTOMER_SIGNED_UP", "CUSTOMER_VEHICLE_CREATED", "CUSTOMER_VEHICLE_UPDATED", "CUSTOMER_VEHICLE_DELETED",
	"CUSTOMER_FAVORITE_HUB_ADDED", "CUSTOMER_FAVORITE_HUB_REMOVED", "CUSTOMER_FAVORITE_CHARGER_ADDED", "CUSTOMER_FAVORITE_CHARGER_REMOVED",
	"CUSTOMER_ACCOUNT_DELETED", "COW_ADDRESS_CREATED", "COW_ADDRESS_UPDATED", "COW_ADDRESS_DEFAULT_CHANGED", "COW_ADDRESS_REMOVED",
	"COW_DRIVER_LOGIN_SUCCEEDED", "COW_DRIVER_LOGOUT", "COW_DRIVER_LOGOUT_ALL", "COW_DRIVER_SESSION_REVOKED", "COW_DRIVER_OTHER_DEVICES_LOGGED_OUT", "COW_DRIVER_PASSWORD_RESET", "COW_DRIVER_PASSWORD_CHANGED",
	"COW_DRIVER_DUTY_STARTED", "COW_UNIT_MODE_CHANGED",
}

// catalog has a sentence for every action staff or the platform can take. A
// test walks the source and fails when a new audit action is missing here.
var catalog = map[string]action{
	// Hubs, chargers and GST.
	"HUB_CREATED":                     {AreaHubs, "HUB", "hub_id", func(row facts) string { return "created hub " + row.name("hub_id", row.text("name")) }},
	"HUB_UPDATED":                     {AreaHubs, "HUB", "hub_id", func(row facts) string { return "changed hub " + row.name("hub_id", "") + row.fieldList() }},
	"HUB_DELETED":                     {AreaHubs, "HUB", "hub_id", func(row facts) string { return "deleted hub " + row.or(row.text("name"), "(name not recorded)") }},
	"HUB_CUSTOMER_VISIBILITY_UPDATED": {AreaHubs, "HUB", "hub_id", func(row facts) string { return row.showOrHide("customer_visible") + " hub " + row.name("hub_id", "") }},
	"HUB_GST_ASSIGNED": {AreaHubs, "HUB", "hub_id", func(row facts) string {
		return "put GST profile " + row.name("gst_id", "") + " on hub " + row.name("hub_id", "")
	}},
	"HUB_GST_UPDATED": {AreaHubs, "HUB", "hub_id", func(row facts) string {
		return "changed the GST profile of hub " + row.name("hub_id", "") + " to " + row.name("gst_id", "")
	}},
	"HUB_GST_UNASSIGNED": {AreaHubs, "HUB", "hub_id", func(row facts) string { return "took the GST profile off hub " + row.name("hub_id", "") }},
	"CHARGER_CREATED":    {AreaHubs, "CHARGER", "charger_id", func(row facts) string { return "added charger " + row.name("charger_id", "") }},
	"CHARGER_UPDATED":    {AreaHubs, "CHARGER", "charger_id", func(row facts) string { return "changed charger " + row.name("charger_id", "") + row.fieldList() }},
	"CHARGER_DELETED":    {AreaHubs, "CHARGER", "charger_id", func(row facts) string { return "deleted charger " + row.name("charger_id", "") }},
	"CHARGER_STATUS_UPDATED": {AreaHubs, "CHARGER", "charger_id", func(row facts) string {
		return "set charger " + row.name("charger_id", "") + " to " + plain(row.text("status"))
	}},
	"CHARGER_CUSTOMER_VISIBILITY_UPDATED": {AreaHubs, "CHARGER", "charger_id", func(row facts) string {
		return row.showOrHide("customer_visibility") + " charger " + row.name("charger_id", "")
	}},
	"CHARGER_HUB_REASSIGNED": {AreaHubs, "CHARGER", "charger_id", func(row facts) string {
		words := "moved charger " + row.name("charger_id", "")
		if row.has("previous_hub_id") {
			words += " from hub " + row.name("previous_hub_id", "")
		}
		return words + " to hub " + row.name("new_hub_id", "")
	}},
	"CHARGER_HUB_UNASSIGNED": {AreaHubs, "CHARGER", "charger_id", func(row facts) string {
		return "took charger " + row.name("charger_id", "") + " out of hub " + row.name("previous_hub_id", "")
	}},
	"CHARGER_COMMAND_SENT": {AreaHubs, "CHARGER", "charger_id", func(row facts) string {
		words := "sent " + commandWords(row.text("kind")) + " to charger " + row.name("charger_id", row.text("charger_code"))
		if number := row.text("connector_number"); number != "" && number != "0" {
			words += ", connector " + number
		}
		return words
	}},

	// Prices.
	"HUB_TARIFF_CREATED": {AreaPrices, "HUB", "hub_id", func(row facts) string { return "added a price for hub " + row.name("hub_id", "") }},
	"HUB_TARIFF_UPDATED": {AreaPrices, "HUB", "hub_id", func(row facts) string { return row.priceChange(row.ofTarget("hub", "hub_id")) }},
	"HUB_TARIFF_DELETED": {AreaPrices, "HUB", "target_id", func(row facts) string {
		return "deleted " + row.deletedPrice() + " of hub " + row.name("target_id", "")
	}},
	"CHARGER_TARIFF_CREATED": {AreaPrices, "CHARGER", "charger_id", func(row facts) string { return "added a price for charger " + row.name("charger_id", "") }},
	"CHARGER_TARIFF_UPDATED": {AreaPrices, "CHARGER", "charger_id", func(row facts) string { return row.priceChange(row.ofTarget("charger", "charger_id")) }},
	"CHARGER_TARIFF_DELETED": {AreaPrices, "CHARGER", "target_id", func(row facts) string {
		return "deleted " + row.deletedPrice() + " of charger " + row.name("target_id", "")
	}},
	"USER_GROUP_TARIFF_CREATED": {AreaPrices, "CUSTOMER_GROUP", "user_group_id", func(row facts) string { return "added a price for customer group " + row.name("user_group_id", "") }},
	"USER_GROUP_TARIFF_UPDATED": {AreaPrices, "CUSTOMER_GROUP", "user_group_id", func(row facts) string {
		return row.priceChange(row.ofTarget("customer group", "user_group_id"))
	}},
	"USER_GROUP_TARIFF_DELETED": {AreaPrices, "CUSTOMER_GROUP", "target_id", func(row facts) string {
		return "deleted " + row.deletedPrice() + " of customer group " + row.name("target_id", "")
	}},
	"GST_CREATED": {AreaPrices, "GST_PROFILE", "gst_id", func(row facts) string { return "created GST profile " + row.name("gst_id", row.text("name")) }},
	"GST_UPDATED": {AreaPrices, "GST_PROFILE", "gst_id", func(row facts) string { return "changed GST profile " + row.name("gst_id", "") + row.fieldList() }},
	"COW_PRICE_SHEET_CREATED": {AreaPrices, "ZONE", "zone_id", func(row facts) string {
		return "set the first " + row.vanPriceOf() + ": " + row.unitPrice(row.details)
	}},
	"COW_PRICE_SHEET_VERSION_PUBLISHED": {AreaPrices, "ZONE", "zone_id", func(row facts) string {
		words := "changed the " + row.vanPriceOf()
		if old := row.fields("previous_fields"); old["price_per_unit"] != nil {
			words += " from " + row.unitPrice(old) + " to " + row.unitPrice(row.details)
		} else {
			words += " to " + row.unitPrice(row.details)
		}
		if from := row.moment("effective_from"); from != nil && from.After(row.at) {
			words += ", starting " + inIndia(*from)
		}
		return words
	}},
	"COW_PRICE_SHEET_ACTIVATED":      {AreaPrices, "ZONE", "zone_id", func(row facts) string { return "turned on the " + row.vanPriceOf() }},
	"COW_PRICE_SHEET_DEACTIVATED":    {AreaPrices, "ZONE", "zone_id", func(row facts) string { return "turned off the " + row.vanPriceOf() }},
	"COW_ROAMING_POLICY_CREATED":     {AreaPrices, "", "", say("set the van booking fee rules")},
	"COW_ROAMING_POLICY_UPDATED":     {AreaPrices, "", "", say("changed the van booking fee rules")},
	"COW_ROAMING_POLICY_ACTIVATED":   {AreaPrices, "", "", say("turned on the van booking fee rules")},
	"COW_ROAMING_POLICY_DEACTIVATED": {AreaPrices, "", "", say("turned off the van booking fee rules")},

	// Customers and their groups.
	"USER_GROUP_CREATED": {AreaCustomers, "CUSTOMER_GROUP", "user_group_id", func(row facts) string { return "created customer group " + row.name("user_group_id", row.text("name")) }},
	"USER_GROUP_UPDATED": {AreaCustomers, "CUSTOMER_GROUP", "user_group_id", func(row facts) string {
		return "changed customer group " + row.name("user_group_id", "") + row.fieldList()
	}},
	"USER_GROUP_DELETED": {AreaCustomers, "CUSTOMER_GROUP", "user_group_id", func(row facts) string {
		return "deleted customer group " + row.or(row.text("name"), "(name not recorded)")
	}},
	"USER_GROUP_MEMBER_ADDED": {AreaCustomers, "CUSTOMER", "customer_id", func(row facts) string {
		return "added " + row.customer("customer_id") + " to customer group " + row.name("user_group_id", "")
	}},
	"USER_GROUP_MEMBER_REMOVED": {AreaCustomers, "CUSTOMER", "customer_id", func(row facts) string {
		return "removed " + row.customer("customer_id") + " from customer group " + row.name("user_group_id", "")
	}},
	"CUSTOMER_BLOCKED":   {AreaCustomers, "CUSTOMER", entityKey, func(row facts) string { return "blocked " + row.customer(entityKey) }},
	"CUSTOMER_UNBLOCKED": {AreaCustomers, "CUSTOMER", entityKey, func(row facts) string { return "unblocked " + row.customer(entityKey) }},
	"CUSTOMER_WALLET_ADJUSTED": {AreaCustomers, "CUSTOMER", entityKey, func(row facts) string {
		words := "added " + rupees(row.details["amount"]) + " to the wallet of "
		if row.text("direction") == string(constants.WalletTransactionTypeDebit) {
			words = "took " + rupees(row.details["amount"]) + " from the wallet of "
		}
		words += row.customer(entityKey)
		if label := constants.WalletAdjustmentReasonLabel(row.text("reason_category")); label != "" {
			words += " (" + label + ")"
		}
		return words
	}},

	// Charges.
	"CHARGING_SESSION_CLOSED_BY_STAFF": {AreaCharges, "CHARGE", entityKey, func(row facts) string { return "closed a charge" + row.chargeOf() + row.billed() }},
	"CHARGING_SESSION_CLOSE_REQUESTED": {AreaCharges, "CHARGE", entityKey, func(row facts) string {
		return "asked to close a charge" + row.chargeOf() + "; it closes once the charger can be reached"
	}},
	"CHARGING_SESSION_BILLED_BY_STAFF":               {AreaCharges, "CHARGE", entityKey, func(row facts) string { return "billed an ended charge by hand" + row.chargeOf() + row.billed() }},
	"CPO_CHARGING_SESSION_INVOICE_DELIVERY_RECOVERY": {AreaCharges, "CHARGE", "session_id", say("sent a charge's invoice email again")},

	// Zones, vans and their vehicles.
	"COW_ZONE_CREATED":     {AreaVans, "ZONE", entityKey, func(row facts) string { return "created Zone " + row.name(entityKey, row.text("name")) }},
	"COW_ZONE_UPDATED":     {AreaVans, "ZONE", entityKey, func(row facts) string { return "changed Zone " + row.name(entityKey, row.text("name")) }},
	"COW_ZONE_ACTIVATED":   {AreaVans, "ZONE", entityKey, func(row facts) string { return "opened Zone " + row.name(entityKey, row.text("name")) }},
	"COW_ZONE_DEACTIVATED": {AreaVans, "ZONE", entityKey, func(row facts) string { return "closed Zone " + row.name(entityKey, row.text("name")) }},
	"COW_VEHICLE_CREATED":  {AreaVans, "VEHICLE", entityKey, func(row facts) string { return "added vehicle " + row.name(entityKey, row.text("registration_number")) }},
	"COW_VEHICLE_UPDATED": {AreaVans, "VEHICLE", entityKey, func(row facts) string {
		return "changed vehicle " + row.name(entityKey, row.text("registration_number"))
	}},
	"COW_VEHICLE_STATUS_CHANGED": {AreaVans, "VEHICLE", entityKey, func(row facts) string {
		return "set vehicle " + row.name(entityKey, "") + " to " + plain(row.text("to_status"))
	}},
	"COW_VEHICLE_RETIRED": {AreaVans, "VEHICLE", entityKey, func(row facts) string { return "retired vehicle " + row.name(entityKey, "") }},
	"COW_UNIT_CREATED":    {AreaVans, "VAN", entityKey, func(row facts) string { return "created van " + row.name(entityKey, row.text("code")) }},
	"COW_UNIT_UPDATED":    {AreaVans, "VAN", entityKey, func(row facts) string { return "changed van " + row.name(entityKey, row.text("code")) }},
	"COW_UNIT_STATUS_CHANGED": {AreaVans, "VAN", entityKey, func(row facts) string {
		return "set van " + row.name(entityKey, row.text("code")) + " to " + plain(row.text("status"))
	}},
	"COW_UNIT_RETIRED": {AreaVans, "VAN", entityKey, func(row facts) string { return "retired van " + row.name(entityKey, row.text("code")) }},
	"COW_UNIT_ZONE_ASSIGNED": {AreaVans, "VAN", entityKey, func(row facts) string {
		return "put van " + row.name(entityKey, row.text("code")) + " in Zone " + row.name("zone_id", "") + " as " + plain(row.text("operating_mode"))
	}},
	"COW_UNIT_ZONE_UNASSIGNED": {AreaVans, "VAN", entityKey, func(row facts) string {
		return "took van " + row.name(entityKey, row.text("code")) + " out of its Zone"
	}},
	"COW_UNIT_DRIVER_ASSIGNED": {AreaVans, "VAN", entityKey, func(row facts) string {
		return "gave van " + row.name(entityKey, "") + " to Driver " + row.name("driver_id", "")
	}},
	"COW_UNIT_DRIVER_UNASSIGNED": {AreaVans, "VAN", entityKey, func(row facts) string {
		return "took van " + row.name(entityKey, "") + " back from Driver " + row.name("driver_id", "")
	}},
	"COW_UNIT_TELEMETRY_RECORDED": {AreaVans, "VAN", entityKey, func(row facts) string { return "typed in a reading for van " + row.name(entityKey, "") }},
	"COW_UNIT_FIXED_SPOT_SET": {AreaVans, "VAN", entityKey, func(row facts) string {
		return "set the spot of van " + row.name(entityKey, "") + " to " + row.or(row.text("label"), "a new place")
	}},
	"COW_UNIT_FIXED_SPOT_CLEARED":  {AreaVans, "VAN", entityKey, func(row facts) string { return "cleared the spot of van " + row.name(entityKey, "") }},
	"COW_ROAMING_SETTINGS_CREATED": {AreaVans, "ZONE", "zone_id", func(row facts) string { return "set the van booking settings" + row.ofZone() }},
	"COW_ROAMING_SETTINGS_UPDATED": {AreaVans, "ZONE", "zone_id", func(row facts) string { return "changed the van booking settings" + row.ofZone() }},

	// Drivers.
	"COW_DRIVER_CREATED":         {AreaDrivers, "DRIVER", entityKey, func(row facts) string { return "added Driver " + row.name(entityKey, "") }},
	"COW_DRIVER_DETAILS_UPDATED": {AreaDrivers, "DRIVER", entityKey, func(row facts) string { return "changed the details of Driver " + row.name(entityKey, "") }},
	"COW_DRIVER_SUSPENDED":       {AreaDrivers, "DRIVER", entityKey, func(row facts) string { return "suspended Driver " + row.name(entityKey, "") }},
	"COW_DRIVER_REINSTATED":      {AreaDrivers, "DRIVER", entityKey, func(row facts) string { return "let Driver " + row.name(entityKey, "") + " work again" }},
	"COW_DRIVER_DUTY_ENDED":      {AreaDrivers, "DRIVER", entityKey, func(row facts) string { return "ended the shift of Driver " + row.name(entityKey, "") }},
	"COW_DRIVER_MODE_SWITCH_CHANGED": {AreaDrivers, "DRIVER", entityKey, func(row facts) string {
		if row.details["mode_switch_allowed"] == true {
			return "let Driver " + row.name(entityKey, "") + " switch the van between fixed and roaming"
		}
		return "stopped Driver " + row.name(entityKey, "") + " from switching the van between fixed and roaming"
	}},
	"COW_DRIVER_DOCUMENT_UPLOADED": {AreaDrivers, "DRIVER", "driver_id", func(row facts) string { return "stored a document of Driver " + row.name("driver_id", "") }},
	"COW_DRIVER_DOCUMENT_DELETED":  {AreaDrivers, "DRIVER", "driver_id", func(row facts) string { return "deleted a document of Driver " + row.name("driver_id", "") }},
	"COW_DUTY_POLICY_UPDATED": {AreaDrivers, "", "", func(row facts) string {
		return "changed the longest shift from " + minutes(row.text("from_minutes")) + " to " + minutes(row.text("to_minutes"))
	}},

	// Van bookings.
	"COW_ROAMING_BOOKING_OFFICE_ASSIGNED": {AreaBookings, "VAN_BOOKING", entityKey, func(row facts) string { return "gave a booking to van " + row.name("unit_id", "") }},
	"COW_ROAMING_BOOKING_OFFICE_REASSIGNED": {AreaBookings, "VAN_BOOKING", entityKey, func(row facts) string {
		return "moved a booking from van " + row.name("from_unit_id", "") + " to van " + row.name("to_unit_id", "")
	}},
	"COW_ROAMING_BOOKING_OFFICE_CANCELLED": {AreaBookings, "VAN_BOOKING", entityKey, say("cancelled a van booking")},

	// Staff.
	"CPO_STAFF_CREATED": {AreaStaff, "STAFF", "membership_id", func(row facts) string {
		return "added " + row.name("membership_id", "") + " to the staff as " + plain(row.text("role"))
	}},
	"CPO_STAFF_UPDATED":         {AreaStaff, "STAFF", "membership_id", func(row facts) string { return "changed the role or permissions of " + row.name("membership_id", "") }},
	"CPO_STAFF_ACTIVE":          {AreaStaff, "STAFF", "membership_id", func(row facts) string { return "let " + row.name("membership_id", "") + " work again" }},
	"CPO_STAFF_SUSPENDED":       {AreaStaff, "STAFF", "membership_id", func(row facts) string { return "suspended " + row.name("membership_id", "") }},
	"CPO_STAFF_REVOKED":         {AreaStaff, "STAFF", "membership_id", func(row facts) string { return "removed " + row.name("membership_id", "") + " from the staff" }},
	"CPO_ADMIN_PROFILE_UPDATED": {AreaStaff, "", "", say("changed their own profile")},

	"CUSTOMER_NEWS_CREATED":   {AreaCustomers, "", "", func(row facts) string { return "wrote a message to customers: \"" + row.text("title") + "\"" }},
	"CUSTOMER_NEWS_UPDATED":   {AreaCustomers, "", "", func(row facts) string { return "changed a waiting message to customers: \"" + row.text("title") + "\"" }},
	"CUSTOMER_NEWS_CANCELLED": {AreaCustomers, "", "", func(row facts) string { return "cancelled a message to customers: \"" + row.text("title") + "\"" }},

	// Support.
	"SUPPORT_TICKET_CREATED": {AreaSupport, "SUPPORT_TICKET", entityKey, say("opened a support ticket with TransEV")},
	"SUPPORT_TICKET_REPLIED": {AreaSupport, "SUPPORT_TICKET", entityKey, func(row facts) string {
		if row.details["reopened"] == true {
			return "replied to TransEV on a support ticket and opened it again"
		}
		return "replied to TransEV on a support ticket"
	}},
	"CUSTOMER_TICKET_REPLIED": {AreaSupport, "CUSTOMER_TICKET", entityKey, func(row facts) string { return "replied to " + row.customer("customer_id") + "'s ticket" }},
	"CUSTOMER_TICKET_STATUS_CHANGED": {AreaSupport, "CUSTOMER_TICKET", entityKey, func(row facts) string {
		return "changed " + row.customer("customer_id") + "'s ticket from " + plain(row.text("from")) + " to " + plain(row.text("to"))
	}},

	// Settings and reports.
	"CPO_ALERT_SETTINGS_UPDATED": {AreaSettings, "", "", func(row facts) string { return row.alertChange() }},
	"CPO_NOTIFICATION_RULE_UPDATED": {AreaSettings, "", "", func(row facts) string {
		people := "customers"
		if row.text("audience") == "DRIVER" {
			people = "Drivers"
		}
		if row.details["may_switch_off"] == true {
			return "let " + people + " switch off \"" + row.text("topic") + "\" messages"
		}
		return "made \"" + row.text("topic") + "\" messages required for " + people
	}},
	"CPO_SETTINGS_UPDATED":                {AreaSettings, "", "", func(row facts) string { return row.settingsChange() }},
	"CPO_MAILBOX_CONNECTED":               {AreaSettings, "", "", func(row facts) string { return "connected the company's own mailbox (" + row.text("host") + ")" }},
	"CPO_MAILBOX_REMOVED":                 {AreaSettings, "", "", func(facts) string { return "disconnected the company's own mailbox" }},
	"CPO_INTEGRATION_CREDENTIALS_SET":     {AreaSettings, "", "", func(row facts) string { return "saved the " + title(row.text("provider")) + " keys" }},
	"CPO_INTEGRATION_CREDENTIALS_REMOVED": {AreaSettings, "", "", func(row facts) string { return "removed the " + title(row.text("provider")) + " keys" }},
	"REPORT_DOWNLOADED": {AreaReports, "", "", func(row facts) string {
		return "downloaded the " + reportWords(row.text("report")) + " file for " + plain(row.text("from")) + " to " + plain(row.text("to"))
	}},

	// Staff sign-ins, shown only when asked for.
	"AUTH_LOGIN_SUCCEEDED":  {AreaSignIns, "", "", say("signed in")},
	"AUTH_LOGOUT":           {AreaSignIns, "", "", say("signed out")},
	"AUTH_LOGOUT_ALL":       {AreaSignIns, "", "", say("signed out everywhere")},
	"AUTH_SESSION_REVOKED":  {AreaSignIns, "", "", say("ended one of their own sign-ins")},
	"AUTH_PASSWORD_CHANGED": {AreaSignIns, "", "", say("changed their password")},

	// The platform. No person and no reason is ever shown for these.
	"CPO_CREATED":                         {AreaPlatform, "", "", say("created this account")},
	"CPO_PROFILE_UPDATED":                 {AreaPlatform, "", "", say("changed the company profile")},
	"CPO_APP_ID_SET_LIVE":                 {AreaPlatform, "", "", say("made the customer app live")},
	"CPO_PRIMARY_ADMIN_REPLACED":          {AreaPlatform, "", "", say("changed the main administrator")},
	"CPO_PRIMARY_ADMIN_RESTORED":          {AreaPlatform, "", "", say("restored the main administrator")},
	"CPO_PRIMARY_ADMIN_ONBOARDING_RESENT": {AreaPlatform, "", "", say("sent the main administrator's welcome email again")},
	"CPO_ADMIN_SESSIONS_REVOKED":          {AreaPlatform, "", "", say("signed the main administrator out everywhere")},
	"CPO_STATUS_PENDING":                  {AreaPlatform, "", "", say("set this account to pending")},
	"CPO_STATUS_ACTIVE":                   {AreaPlatform, "", "", say("activated this account")},
	"CPO_STATUS_SUSPENDED":                {AreaPlatform, "", "", say("suspended this account")},
	"CPO_MODULE_COW_CHANGED": {AreaPlatform, "", "", func(row facts) string {
		if row.details["new_enabled"] == true {
			return "turned on Charging on Wheels"
		}
		return "turned off Charging on Wheels"
	}},
}
