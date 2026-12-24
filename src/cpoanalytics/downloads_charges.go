package cpoanalytics

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletsite"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var siteNames = map[string]string{
	walletsite.KindHub:        "Hub",
	walletsite.KindCowFixed:   "Van at its spot",
	walletsite.KindCowRoaming: "Van booking",
	SiteUnknown:               "Not recorded",
}

var endNames = map[string]string{
	EndNoWord:         "Closed without the charger's word",
	EndLimit:          "Limit reached",
	EndStoppedInApp:   "Stopped from the app or office",
	EndUnplugged:      "Ended at the charger",
	EndChargerProblem: "Charger problem",
	EndNotKnown:       "Not known",
}

// chargingSessionsReport is every charge that counts in the range (the same
// ones as on the screens). A charge under a van booking has no money of its
// own: it is in the van bookings file, so the two files never count it twice.
var chargingSessionsReport = report{
	columns: []string{"Billed at (IST)", "Started (IST)", "Ended (IST)", "Minutes", "Place type", "Place", "Charger", "Charger ID", "Customer", "Email", "Phone", "kWh",
		"Paid (INR)", "GST in it (INR)", "Later extra in it (INR)", "Given back (INR)", "Correction taken (INR)", "How it ended", "Invoice number", "Charge ID", "Van booking ID"},
	fill: func(database *gorm.DB, of scope, write func(...any) error) error {
		type row struct {
			ID                  uuid.UUID
			CountedAt           time.Time
			StartTime, EndTime  time.Time
			Site                string
			Place               *string
			ChargerName, Code   string
			TotalKWh            decimal.Decimal `gorm:"column:total_kwh"`
			Paid, GST, Extra    decimal.Decimal
			GivenBack, TakenFor decimal.Decimal
			Ending              string
			InvoiceNumber       *string
			BookingID           *uuid.UUID
			Person
		}
		return each(database, func(charge row) error {
			name, email, phone := of.contact(charge.Person)
			var paid, gst, extra, back, taken any
			if charge.BookingID == nil {
				paid, gst, extra, back, taken = charge.Paid, charge.GST, charge.Extra, charge.GivenBack, charge.TakenFor
			}
			minutes := decimal.NewFromFloat(charge.EndTime.Sub(charge.StartTime).Minutes()).StringFixed(1)
			return write(charge.CountedAt, charge.StartTime, charge.EndTime, minutes, siteNames[charge.Site], charge.Place, charge.ChargerName, charge.Code, name, email, phone, energy(charge.TotalKWh),
				paid, gst, extra, back, taken, endNames[charge.Ending], charge.InvoiceNumber, charge.ID, charge.BookingID)
		}, `WITH `+chargesSQL+` SELECT r.id, r.counted_at, r.start_time, r.end_time, r.site, r.total_kwh, r.booking_id, c.charger_name, c.charger_id AS code, `+endSQL+` AS ending,
                CASE r.site WHEN '`+walletsite.KindHub+`' THEN h.name WHEN '`+SiteUnknown+`' THEN NULL ELSE z.name END AS place, u.full_name, u.email, u.phone,
                COALESCE(m.paid, 0) AS paid, COALESCE(m.gst, 0) AS gst, COALESCE(m.extra, 0) AS extra, COALESCE(a.given, 0) AS given_back, COALESCE(a.taken, 0) AS taken_for,
                COALESCE(v.invoice_number, bv.invoice_number) AS invoice_number
            FROM charge_rows r JOIN charging_sessions s ON s.cpo_id = ? AND s.id = r.id
            JOIN chargers c ON c.cpo_id = s.cpo_id AND c.id = s.charger_id
            JOIN customers u ON u.cpo_id = s.cpo_id AND u.id = s.customer_id
            LEFT JOIN hubs h ON h.cpo_id = s.cpo_id AND h.id = r.hub_id
            LEFT JOIN charging_start_intents i ON i.cpo_id = s.cpo_id AND i.id = s.start_intent_id
            LEFT JOIN cow_roaming_bookings b ON b.cpo_id = s.cpo_id AND b.id = s.roaming_booking_id
            LEFT JOIN cow_zones z ON z.cpo_id = s.cpo_id AND z.id = COALESCE(b.zone_id, i.cow_zone_id)
            LEFT JOIN charging_session_invoices v ON v.session_id = s.id
            LEFT JOIN cow_roaming_booking_invoices bv ON bv.cpo_id = s.cpo_id AND bv.booking_id = s.roaming_booking_id
            CROSS JOIN LATERAL (SELECT `+rateSQL("s.tax_snapshot", "cgst_rate")+` AS cgst, `+rateSQL("s.tax_snapshot", "sgst_rate")+` AS sgst, `+rateSQL("s.tax_snapshot", "igst_rate")+` AS igst OFFSET 0) g
            LEFT JOIN LATERAL (SELECT SUM(w.amount) AS paid, SUM(w.amount) FILTER (WHERE w.idempotency_key LIKE 'charging-late-completion-%') AS extra,
                    SUM(ROUND(n.base * g.cgst / 100, 2) + ROUND(n.base * g.sgst / 100, 2) + ROUND(n.base * g.igst / 100, 2)) AS gst
                FROM wallet_transactions w CROSS JOIN LATERAL (SELECT w.amount / (1 + (g.cgst + g.sgst + g.igst) / 100) AS base OFFSET 0) n
                WHERE w.cpo_id = s.cpo_id AND w.session_id = s.id AND w.status = 'COMPLETED' AND w.transaction_type = 'DEBIT') m ON true
            LEFT JOIN LATERAL (SELECT SUM(x.amount) FILTER (WHERE x.direction = 'CREDIT') AS given, SUM(x.amount) FILTER (WHERE x.direction = 'DEBIT') AS taken
                FROM wallet_adjustments x WHERE x.charging_session_id = s.id) a ON true
            ORDER BY r.counted_at, r.id`, of.cpoID, of.Start, of.End, of.Start, of.End, of.cpoID)
	},
}

// walletLedgerReport is every movement of customers' money. Its sums are the
// money view's wallet_in and wallet_out.
var walletLedgerReport = report{
	columns: []string{"Date (IST)", "Customer", "Email", "Phone", "Type", "In (INR)", "Out (INR)", "Reason", "Place type", "Place", "Charge or booking ID", "Entry ID"},
	fill: func(database *gorm.DB, of scope, write func(...any) error) error {
		type row struct {
			ID        uuid.UUID
			CreatedAt time.Time
			Amount    decimal.Decimal
			Credit    bool
			Kind      string
			Reason    *string
			Site      *string
			Place     *string
			OwnerID   *uuid.UUID
			Person
		}
		return each(database, func(entry row) error {
			name, email, phone := of.contact(entry.Person)
			var in, out, reason, site any = nil, entry.Amount, nil, nil
			if entry.Credit {
				in, out = entry.Amount, nil
			}
			if entry.Reason != nil {
				reason = constants.WalletAdjustmentReasonLabel(*entry.Reason)
			}
			if entry.Site != nil {
				site = siteNames[*entry.Site]
			}
			return write(entry.CreatedAt, name, email, phone, entry.Kind, in, out, reason, site, entry.Place, entry.OwnerID, entry.ID)
		}, `SELECT e.*, CASE e.site WHEN '`+walletsite.KindHub+`' THEN h.name WHEN '`+SiteUnknown+`' THEN NULL ELSE z.name END AS place FROM (
                SELECT w.id, w.cpo_id, w.created_at, w.amount, w.transaction_type = 'CREDIT' AS credit, a.reason_category AS reason, u.full_name, u.email, u.phone,
                    CASE WHEN w.recharge_order_id IS NOT NULL THEN 'Top-up' WHEN a.action = '`+constants.WalletAdjustmentCreditOffice+`' THEN 'Office credit' WHEN a.id IS NOT NULL THEN 'Office correction'
                        WHEN w.idempotency_key LIKE 'charging-late-completion-%' THEN 'Charge, later extra' WHEN w.idempotency_key LIKE 'roaming-booking-late-%' THEN 'Van booking, later extra'
                        WHEN w.roaming_booking_id IS NOT NULL THEN 'Van booking' WHEN w.session_id IS NOT NULL THEN 'Charge' ELSE 'Other' END AS kind,
                    CASE WHEN w.roaming_booking_id IS NOT NULL THEN '`+walletsite.KindCowRoaming+`' WHEN w.session_id IS NOT NULL THEN COALESCE(`+walletsite.SessionKindSQL("s", "i", "c")+`, '`+SiteUnknown+`') END AS site,
                    CASE WHEN s.id IS NOT NULL THEN `+walletsite.SessionHubSQL("s", "i", "c")+` END AS hub_id, COALESCE(b.zone_id, sb.zone_id, i.cow_zone_id) AS zone_id,
                    COALESCE(w.roaming_booking_id, w.session_id, a.roaming_booking_id, a.charging_session_id) AS owner_id
                FROM wallet_transactions w JOIN wallets l ON l.cpo_id = w.cpo_id AND l.id = w.wallet_id JOIN customers u ON u.cpo_id = l.cpo_id AND u.id = l.customer_id
                LEFT JOIN wallet_adjustments a ON a.cpo_id = w.cpo_id AND a.id = w.wallet_adjustment_id
                LEFT JOIN charging_sessions s ON s.cpo_id = w.cpo_id AND s.id = w.session_id
                LEFT JOIN charging_start_intents i ON i.cpo_id = s.cpo_id AND i.id = s.start_intent_id
                LEFT JOIN chargers c ON c.cpo_id = s.cpo_id AND c.id = s.charger_id
                LEFT JOIN cow_roaming_bookings b ON b.cpo_id = w.cpo_id AND b.id = w.roaming_booking_id
                LEFT JOIN cow_roaming_bookings sb ON sb.cpo_id = s.cpo_id AND sb.id = s.roaming_booking_id
                WHERE w.cpo_id = ? AND w.status = 'COMPLETED' AND w.created_at >= ? AND w.created_at < ?) e
            LEFT JOIN hubs h ON h.cpo_id = e.cpo_id AND h.id = e.hub_id LEFT JOIN cow_zones z ON z.cpo_id = e.cpo_id AND z.id = e.zone_id
            ORDER BY e.created_at, e.id`, of.cpoID, of.Start, of.End)
	},
}

var topUpNames = map[string]string{
	"PROVIDER_PENDING": "Not started",
	"PAYMENT_PENDING":  "Waiting for payment",
	"PAID":             "Paid",
	"FAILED":           "Failed",
}

// topUpOffice is the status and note of a top-up whose money was not added by
// itself (migration 000116), by reason.
var topUpOffice = map[string][2]string{
	constants.RechargeOfficeRefunded:       {"Refunded, not added", "The whole payment was refunded in Razorpay."},
	constants.RechargeOfficePartlyRefunded: {topUpNeedsOffice, "Part of it was refunded in Razorpay. Refund the rest there, or add it as an office credit."},
	constants.RechargeOfficeAmountMismatch: {topUpNeedsOffice, "Razorpay shows a different amount or order. Compare it there, then refund it or add an office credit."},
	constants.RechargeOfficeAccountDeleted: {topUpNeedsOffice, "The customer deleted the account. Refund the payment in Razorpay."},
	constants.RechargeOfficeCredited:       {topUpAddedByOffice, "Check that the office credit was for this top-up."},
	constants.RechargeOfficeNotChecked:     {"Not confirmed, needs the office", "Razorpay could not be asked. Look up the order reference there."},
}

const (
	topUpNeedsOffice   = "Paid, needs the office"
	topUpAddedByOffice = "Paid, added by the office"
)

// topUpsReport is every top-up asked for in the range, by how it went. A paid
// one whose money is not in the wallet says so, with what to do in Note.
var topUpsReport = report{
	columns: []string{"Asked at (IST)", "Customer", "Email", "Phone", "Amount (INR)", "Status", "Money added at (IST)", "Payment method", "Payment reference", "Order reference", "Receipt", "Note"},
	fill: func(database *gorm.DB, of scope, write func(...any) error) error {
		type row struct {
			CreatedAt       time.Time
			Amount          decimal.Decimal
			Status          string
			OfficeReason    *string
			OfficeCredited  bool
			AddedAt         *time.Time
			PaymentMethod   *string
			PaymentID       *string
			ProviderOrderID *string
			Receipt         string
			Person
		}
		return each(database, func(order row) error {
			name, email, phone := of.contact(order.Person)
			status := topUpNames[order.Status]
			if order.Status == "PAID" && order.AddedAt == nil {
				status = "Paid, not in the wallet yet"
			}
			var note any
			if order.OfficeReason != nil {
				told := topUpOffice[*order.OfficeReason]
				if order.OfficeCredited && *order.OfficeReason != constants.RechargeOfficeRefunded {
					told = topUpOffice[constants.RechargeOfficeCredited]
				}
				status, note = told[0], told[1]
			}
			return write(order.CreatedAt, name, email, phone, order.Amount, status, order.AddedAt, order.PaymentMethod, order.PaymentID, order.ProviderOrderID, order.Receipt, note)
		}, `SELECT o.created_at, o.amount_minor / 100.0 AS amount, o.status, o.office_reason,
                o.office_reason IS NOT NULL AND EXISTS (SELECT 1 FROM wallet_adjustments a WHERE a.cpo_id = o.cpo_id AND a.customer_id = o.customer_id
                    AND a.reason_category = '`+constants.WalletReasonPaidNotCredited+`' AND a.direction = 'CREDIT' AND a.created_at >= o.created_at) AS office_credited, w.created_at AS added_at, p.payment_method, p.provider_payment_id AS payment_id, o.provider_order_id, o.receipt, u.full_name, u.email, u.phone
            FROM wallet_recharge_orders o JOIN customers u ON u.cpo_id = o.cpo_id AND u.id = o.customer_id
            LEFT JOIN wallet_transactions w ON w.cpo_id = o.cpo_id AND w.wallet_id = o.wallet_id AND w.recharge_order_id = o.id AND w.status = 'COMPLETED'
            LEFT JOIN LATERAL (SELECT x.payment_method, x.provider_payment_id FROM wallet_recharge_payments x WHERE x.cpo_id = o.cpo_id AND x.recharge_order_id = o.id
                ORDER BY x.status = 'CAPTURED' DESC, x.created_at DESC LIMIT 1) p ON true
            WHERE o.cpo_id = ? AND o.created_at >= ? AND o.created_at < ? ORDER BY o.created_at, o.id`, of.cpoID, of.Start, of.End)
	},
}

var bookingEndNames = map[string]string{
	"CHARGED":            "Charged",
	"CHARGED_FAULT":      "Charged, stopped by a fault",
	"FAILED_STARTS":      "Charge would not start",
	"NO_SHOW":            "Customer did not come",
	"CANNOT_CHARGE":      "Car could not be charged",
	"OFFICE_CANCELLED":   "Cancelled by the office",
	"CUSTOMER_CANCELLED": "Cancelled by the customer",
	"IDLE_AT_VAN_LIST":   "No van picked",
}

// vanBookingsReport is every van booking asked for in the range, with the van
// that served it, else the last one asked.
var vanBookingsReport = report{
	columns: []string{"Asked at (IST)", "Accepted at (IST)", "Van set off (IST)", "Arrived (IST)", "Closed at (IST)", "Zone", "Van", "Driver", "Customer", "Email", "Phone", "Road km", "How it ended", "kWh",
		"Before GST (INR)", "Visit fees in it (INR)", "GST (INR)", "Total (INR)", "Later extra (INR)", "Given back (INR)", "Correction taken (INR)", "Invoice number", "Booking ID"},
	fill: func(database *gorm.DB, of scope, write func(...any) error) error {
		type row struct {
			ID                                                      uuid.UUID
			CreatedAt                                               time.Time
			AcceptedAt, DispatchedAt, ArrivedAt, ClosedAt           *time.Time
			Zone                                                    string
			Van, Driver                                             *string
			Meters                                                  *int64
			CloseReason                                             *string
			BilledWh                                                *int64
			BillBase, BillGST, BillTotal, VisitNet, Extra, Given, T *decimal.Decimal
			InvoiceNumber                                           *string
			Person
		}
		return each(database, func(booking row) error {
			name, email, phone := of.contact(booking.Person)
			var driver, km, charged any = booking.Driver, nil, nil
			if booking.Driver != nil && !of.drivers {
				driver = notShown
			}
			if booking.Meters != nil {
				km = decimal.NewFromInt(*booking.Meters).Shift(-3).StringFixed(1)
			}
			if booking.BilledWh != nil {
				charged = energy(decimal.NewFromInt(*booking.BilledWh).Shift(-3))
			}
			ended := "Still open"
			if booking.CloseReason != nil {
				ended = cmp.Or(bookingEndNames[*booking.CloseReason], *booking.CloseReason)
			}
			return write(booking.CreatedAt, booking.AcceptedAt, booking.DispatchedAt, booking.ArrivedAt, booking.ClosedAt, booking.Zone, booking.Van, driver, name, email, phone, km, ended, charged,
				booking.BillBase, booking.VisitNet, booking.BillGST, booking.BillTotal, booking.Extra, booking.Given, booking.T, booking.InvoiceNumber, booking.ID)
		}, `SELECT b.id, b.created_at, v.accepted_at, v.dispatched_at, v.arrived_at, b.closed_at, z.name AS zone, n.code AS van, d.full_name AS driver, COALESCE(v.road_distance_meters, b.fee_road_meters) AS meters,
                b.close_reason, b.billed_wh, b.bill_base, b.bill_gst, b.bill_total, u.full_name, u.email, u.phone, i.invoice_number, m.extra, a.given, a.taken AS t,
                CASE WHEN b.bill_reason IN ('CHARGED', 'CHARGED_FAULT') THEN LEAST(v.visit_fees, b.bill_base) END AS visit_net
            FROM cow_roaming_bookings b JOIN cow_zones z ON z.cpo_id = b.cpo_id AND z.id = b.zone_id JOIN customers u ON u.cpo_id = b.cpo_id AND u.id = b.customer_id
            LEFT JOIN LATERAL (SELECT x.*, CASE WHEN x.state <> 'DECLINED' THEN x.responded_at END AS accepted_at FROM cow_roaming_booking_vans x WHERE x.cpo_id = b.cpo_id AND x.booking_id = b.id
                ORDER BY (x.responded_at IS NOT NULL AND x.state <> 'DECLINED') DESC, x.responded_at DESC NULLS LAST, x.offered_at DESC, x.id DESC LIMIT 1) v ON true
            LEFT JOIN cow_units n ON n.cpo_id = b.cpo_id AND n.id = v.unit_id LEFT JOIN cow_driver_accounts d ON d.cpo_id = b.cpo_id AND d.id = v.driver_id
            LEFT JOIN cow_roaming_booking_invoices i ON i.cpo_id = b.cpo_id AND i.booking_id = b.id
            LEFT JOIN LATERAL (SELECT SUM(w.amount) AS extra FROM wallet_transactions w WHERE w.roaming_booking_id = b.id AND w.cpo_id = b.cpo_id AND w.status = 'COMPLETED' AND w.idempotency_key LIKE 'roaming-booking-late-%') m ON true
            LEFT JOIN LATERAL (SELECT SUM(x.amount) FILTER (WHERE x.direction = 'CREDIT') AS given, SUM(x.amount) FILTER (WHERE x.direction = 'DEBIT') AS taken FROM wallet_adjustments x WHERE x.roaming_booking_id = b.id) a ON true
            WHERE b.cpo_id = ? AND b.created_at >= ? AND b.created_at < ? ORDER BY b.created_at, b.id`, of.cpoID, of.Start, of.End)
	},
}

// chargersReport is the charger view and the uptime view in one file.
var chargersReport = report{
	columns: []string{"Charger", "Charger ID", "Hub", "Van", "Status", "Connectors", "Charges", "kWh", "Money (INR)", "GST in it (INR)", "Hours in use", "Starts", "Failed starts", "Hours online", "Hours offline", "Hours not known", "Uptime %", "Average rating"},
	fill: func(database *gorm.DB, of scope, write func(...any) error) error {
		rows, _, err := loadChargerRows(database, of.cpoID, of.Period, of.now, nil)
		if err != nil {
			return err
		}
		uptime, err := loadUptime(database, of.cpoID, of.Period, of.now)
		if err != nil {
			return err
		}
		online := map[uuid.UUID]UptimeRow{}
		for _, row := range slices.Concat(uptime.Chargers, uptime.Vans) {
			online[row.ID] = row
		}
		slices.SortFunc(rows, func(a, b ChargerRow) int {
			return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID.String(), b.ID.String()))
		})
		for _, row := range rows {
			van := "No"
			if row.Van {
				van = "Yes"
			}
			var on, off, notKnown, percent any
			if link, known := online[row.ID]; known {
				on, off, notKnown, percent = link.Online, link.Offline, link.NotKnown, link.UptimePercent
			}
			if err := write(row.Name, row.ChargerID, row.HubName, van, row.Status, row.Connectors, row.Charges, row.KWh, row.Money, row.GST, row.HoursInUse,
				row.Starts.Accepted, row.Starts.Failed, on, off, notKnown, percent, row.Rating); err != nil {
				return err
			}
		}
		return nil
	},
}
