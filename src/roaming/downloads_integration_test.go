package roaming

import (
	"encoding/csv"
	"io"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpoanalytics"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/shopspring/decimal"
)

// downloadsAgree checks the files of a CPO with a hub charge, a charge at a
// parked van and van bookings: the charges and bookings files together hold
// every rupee once, and the GST register shows what the invoice service made.
func (f *fixture) downloadsAgree(analytics *cpoanalytics.Service, days cpoanalytics.Query, debits decimal.Decimal) {
	f.t.Helper()
	read := func(name string) []map[string]string {
		f.t.Helper()
		file, err := analytics.Download(bg, f.owner, name, days)
		f.must(err)
		defer file.Close()
		content, err := io.ReadAll(file)
		f.must(err)
		lines, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(content), "\ufeff"))).ReadAll()
		f.must(err)
		rows := []map[string]string{}
		for _, line := range lines[1:] {
			row := map[string]string{}
			for index, column := range lines[0] {
				row[column] = line[index]
			}
			rows = append(rows, row)
		}
		return rows
	}
	sum := func(rows []map[string]string, columns ...string) decimal.Decimal {
		f.t.Helper()
		total := decimal.Zero
		for _, row := range rows {
			for _, column := range columns {
				value, known := row[column]
				if !known {
					f.t.Fatalf("no column %q", column)
				}
				if value != "" {
					total = total.Add(decimal.RequireFromString(value))
				}
			}
		}
		return total
	}
	charges, bookings := read(cpoanalytics.ReportChargingSessions), read(cpoanalytics.ReportVanBookings)
	if got := sum(charges, "Paid (INR)").Add(sum(bookings, "Total (INR)", "Later extra (INR)")); !got.Equal(debits) {
		f.t.Errorf("files hold %s, wallets paid %s", got, debits)
	}
	places := map[string]string{}
	for _, row := range charges {
		places[row["Place type"]] = row["Place"]
	}
	if len(charges) != 3 || places["Hub"] != "North hub" || places["Van booking"] != f.zone.Name || places["Van at its spot"] != f.zone.Name {
		f.t.Errorf("charges = %d at %v", len(charges), places)
	}
	charged, cancelled := bookings[0], bookings[1]
	if len(bookings) != 3 || charged["How it ended"] != "Charged, stopped by a fault" || charged["kWh"] != "3.000" || charged["Visit fees in it (INR)"] != "100.00" || charged["Later extra (INR)"] != "47.20" ||
		charged["Driver"] != "Ravi Kumar" || charged["Arrived (IST)"] == "" || cancelled["How it ended"] != "Cancelled by the customer" || cancelled["Arrived (IST)"] != "" || bookings[2]["How it ended"] != "Still open" {
		f.t.Errorf("bookings = %v", bookings)
	}

	zone, err := time.LoadLocation("Asia/Kolkata")
	f.must(err)
	invoices, err := invoice.NewService(f.database, config.Invoice{StorageRoot: f.t.TempDir(), WorkerPoll: time.Second, BatchSize: 50}, zone)
	f.must(err)
	for _, step := range []error{invoices.ReconcileBookings(bg, 1000), invoices.ReconcileDebitNotes(bg, 1000)} {
		if step != nil {
			f.t.Logf("rows of other tests in the shared database: %v", step)
		}
	}
	register := read(cpoanalytics.ReportGSTRegister)
	want := map[string]decimal.Decimal{}
	for _, row := range bookings {
		want["Invoice"] = want["Invoice"].Add(sum([]map[string]string{row}, "GST (INR)"))
	}
	want["Debit note"] = decimal.RequireFromString("7.20")
	for _, row := range register {
		if row["State"] != f.zone.State || row["GST rate %"] != "18" {
			f.t.Errorf("register row = %v", row)
		}
		want[row["Document"]] = want[row["Document"]].Sub(sum([]map[string]string{row}, "CGST (INR)", "SGST (INR)", "IGST (INR)"))
	}
	if len(register) != 3 || !want["Invoice"].IsZero() || !want["Debit note"].IsZero() {
		f.t.Errorf("register = %v, GST left over %v", register, want)
	}
}
