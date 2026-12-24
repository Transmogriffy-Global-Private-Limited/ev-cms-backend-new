package cpoanalytics

import (
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

var december = Query{From: "2026-12-01", To: "2026-12-22"}

// sheet is a downloaded file read back.
type sheet struct {
	t       *testing.T
	columns map[string]int
	rows    [][]string
}

func (f *fixture) download(principal auth.Principal, name string, query Query) sheet {
	f.t.Helper()
	file, err := f.service.Download(bg, principal, name, query)
	if err != nil {
		f.t.Fatalf("%s: %v", name, err)
	}
	defer file.Close()
	content, err := io.ReadAll(file)
	f.must(err)
	text, marked := strings.CutPrefix(string(content), "\ufeff")
	if !marked {
		f.t.Errorf("%s has no UTF-8 mark", name)
	}
	lines, err := csv.NewReader(strings.NewReader(text)).ReadAll()
	f.must(err)
	result := sheet{t: f.t, columns: map[string]int{}, rows: lines[1:]}
	for index, column := range lines[0] {
		result.columns[column] = index
	}
	equal(f.t, name+" rows", file.Rows, len(result.rows))
	return result
}

func (s sheet) at(row int, column string) string {
	s.t.Helper()
	index, known := s.columns[column]
	if !known || row >= len(s.rows) {
		s.t.Fatalf("no %q in row %d of %v", column, row, s.rows)
	}
	return s.rows[row][index]
}

func (s sheet) sum(column string) string {
	s.t.Helper()
	total := decimal.Zero
	for row := range s.rows {
		if value := s.at(row, column); value != "" {
			total = total.Add(decimal.RequireFromString(value))
		}
	}
	return money(total)
}

func (f *fixture) note(table, prefix string, serial int, session uuid.UUID, amounts [4]string, at time.Time) {
	f.t.Helper()
	f.exec(`INSERT INTO `+table+` (id, cpo_id, customer_id, wallet_transaction_id, session_invoice_id, note_number, financial_year, serial, issued_at, taxable, gst, total,
            snapshot_version, renderer_version, snapshot, generation_status, available_at, created_at, updated_at)
        SELECT gen_random_uuid(), i.cpo_id, i.customer_id, w.id, i.id, ? || '/26-27/' || lpad(?::int::text, 6, '0'), '26-27', ?, ?, ?, ?, ?, 1, 'test',
            jsonb_build_object('gst_percent', '18', 'tax', '{"cgst_rate":"9","sgst_rate":"9","igst_rate":"0"}'::jsonb, 'taxes', ?::jsonb), 'PENDING', now(), now(), now()
        FROM charging_session_invoices i JOIN wallet_transactions w ON w.session_id = i.session_id WHERE i.session_id = ? ORDER BY w.created_at DESC LIMIT 1`,
		prefix, serial, serial, at, amounts[0], amounts[1], amounts[2], amounts[3], session)
}

// Every file reads one company, agrees with the screens to the paisa, and is
// safe to open.
func TestDownloadsWithPostgreSQL(t *testing.T) {
	database := openDatabase(t)
	f, other := newFixture(t, database), newFixture(t, database)
	for _, one := range []*fixture{f, other} {
		charger := one.charger("+Fast", one.hub("North"), "FIXED")
		asha, ravi := one.customer("আশা, \"দাস\"", "300", ist(10, 1, 9, 0)), one.customer("=HYPERLINK(1)", "0", ist(10, 1, 9, 0))
		one.exec(`UPDATE customers SET phone = '+919800000001' WHERE id = ?`, asha.id)
		// Late in the evening of 30 November by UTC, 1 December in India.
		first := one.charge(asha, charger, ist(12, 1, 0, 10), ist(12, 1, 1, 10), ist(12, 1, 1, 15), "10", "118.00")
		second := one.charge(ravi, charger, ist(12, 5, 9, 0), ist(12, 5, 9, 30), ist(12, 5, 9, 30), "5.5", "999.99")
		one.charge(ravi, charger, ist(12, 6, 9, 0), ist(12, 6, 10, 0), ist(12, 6, 10, 0), "1", "59.00") // no invoice yet
		one.charge(asha, charger, ist(11, 30, 22, 0), ist(11, 30, 23, 0), ist(11, 30, 23, 0), "1", "11.80")
		one.debit(ravi, second, "11.80", ist(12, 7, 9, 0), "charging-late-completion-"+second.String())
		one.invoice(asha, first, 1, "118.00", ist(12, 1, 1, 20))
		one.invoice(ravi, second, 3, "999.99", ist(12, 5, 9, 35))
		one.note("debit_notes", "DN", 1, second, [4]string{"10.00", "1.80", "11.80", `[{"name":"CGST","rate":"9","amount":"0.90"},{"name":"SGST","rate":"9","amount":"0.90"}]`}, ist(12, 7, 9, 5))
		one.note("credit_notes", "CN", 1, first, [4]string{"33.33", "6.00", "39.33", `[{"name":"GST","rate":"18","amount":"6.00"}]`}, ist(12, 8, 9, 5))
		one.topUp(asha, "500.00", ist(12, 1, 9, 0))
		one.office(asha, "CREDIT_OFFICE", "CREDIT", "50.00", "GOODWILL", ist(12, 8, 9, 0))
		one.office(asha, "CORRECTION", "DEBIT", "5.00", "OTHER", ist(12, 8, 9, 0))
	}
	view, err := f.service.Money(bg, f.owner, december)
	f.must(err)

	charges := f.download(f.owner, ReportChargingSessions, december)
	equal(t, "charges", len(charges.rows), 3)
	equal(t, "first billed", charges.at(0, "Billed at (IST)")+" "+charges.at(0, "Minutes"), "2026-12-01 01:15:00 60.0")
	equal(t, "names", charges.at(0, "Customer")+"|"+charges.at(1, "Customer")+"|"+charges.at(0, "Phone")+"|"+charges.at(0, "Charger"), `আশা, "দাস"|'=HYPERLINK(1)|91 9800000001|'+Fast`)
	equal(t, "place and end", charges.at(0, "Place type")+" "+charges.at(0, "Place")+" "+charges.at(0, "How it ended"), "Hub North Ended at the charger")
	equal(t, "paid is money earned", charges.sum("Paid (INR)")+" "+charges.sum("GST in it (INR)"), view.Earned.Total+" "+view.Earned.GST)
	equal(t, "extra", charges.at(1, "Later extra in it (INR)")+" "+charges.at(1, "kWh")+" "+charges.at(1, "Invoice number"), "11.80 5.500 INV/26-27/000003")

	ledger := f.download(f.owner, ReportWalletLedger, december)
	equal(t, "ledger agrees with the money view", ledger.sum("In (INR)")+" "+ledger.sum("Out (INR)"), view.WalletIn+" "+view.WalletOut)
	kinds := map[string]int{}
	for row := range ledger.rows {
		kinds[ledger.at(row, "Type")+"/"+ledger.at(row, "Reason")]++
	}
	if len(ledger.rows) != 7 || kinds["Charge/"] != 3 || kinds["Charge, later extra/"] != 1 || kinds["Top-up/"] != 1 || kinds["Office credit/Goodwill"] != 1 || kinds["Office correction/Other"] != 1 {
		t.Errorf("ledger = %v", kinds)
	}

	f.exec(`UPDATE wallet_recharge_orders SET created_at = ? WHERE cpo_id = ?`, ist(12, 1, 8, 59), f.cpo)
	topUps := f.download(f.owner, ReportTopUps, december)
	equal(t, "top-up", topUps.at(0, "Amount (INR)")+" "+topUps.at(0, "Status")+" "+topUps.at(0, "Money added at (IST)"), "500.00 Paid 2026-12-01 09:00:00")
	equal(t, "nothing to do", topUps.at(0, "Note"), "")
	var ravi testCustomer
	f.must(f.db.Raw(`SELECT c.id, w.id AS wallet FROM customers c JOIN wallets w ON w.customer_id = c.id WHERE c.cpo_id = ? AND c.full_name LIKE '=HYPER%'`, f.cpo).Row().Scan(&ravi.id, &ravi.wallet))
	left := func(reason string, day int) {
		id := uuid.New()
		f.exec(`INSERT INTO wallet_recharge_orders (id, cpo_id, customer_id, wallet_id, idempotency_key, amount_minor, receipt, status, office_reason, created_at) VALUES (?, ?, ?, ?, ?, 10000, 'r', 'PAYMENT_PENDING', ?, ?)`,
			id, f.cpo, ravi.id, ravi.wallet, id.String(), reason, ist(12, day, 9, 0))
	}
	for index, reason := range []string{"REFUNDED", "PARTLY_REFUNDED", "AMOUNT_MISMATCH", "ACCOUNT_DELETED", "OFFICE_CREDITED", "NOT_CHECKED"} {
		left(reason, 10+index)
	}
	statuses := func() (all []string) {
		file := f.download(f.owner, ReportTopUps, december)
		for row := 1; row < len(file.rows); row++ {
			if file.at(row, "Note") == "" {
				t.Errorf("top-up left for the office without a note: %v", file.rows[row])
			}
			all = append(all, file.at(row, "Status"))
		}
		return all
	}
	equal(t, "left for the office", strings.Join(statuses(), " | "),
		"Refunded, not added | Paid, needs the office | Paid, needs the office | Paid, needs the office | Paid, added by the office | Not confirmed, needs the office")
	// Once the office has added the money by hand the file says so.
	f.office(ravi, "CREDIT_OFFICE", "CREDIT", "100.00", "PAID_NOT_CREDITED", ist(12, 12, 9, 0))
	equal(t, "settled by hand", strings.Join(statuses(), " | "),
		"Refunded, not added | Paid, added by the office | Paid, added by the office | Paid, needs the office | Paid, added by the office | Not confirmed, needs the office")

	chargers := f.download(f.owner, ReportChargers, december)
	equal(t, "charger", chargers.at(0, "Money (INR)")+" "+chargers.at(0, "Charges")+" "+chargers.at(0, "Hours in use")+" "+chargers.at(0, "Hub"), "1188.79 3 2.5 North")
	equal(t, "van bookings", len(f.download(f.owner, ReportVanBookings, december).rows), 0)

	register, summary := f.download(f.owner, ReportGSTRegister, december), f.download(f.owner, ReportGSTSummary, december)
	equal(t, "register", len(register.rows), 4)
	equal(t, "credit note", strings.Join(register.rows[3][1:5], " "), "Credit note CN/26-27/000001 INV/26-27/000001 2026-12-01 01:20:00")
	equal(t, "one GST line is halved", register.at(3, "Taxable (INR)")+" "+register.at(3, "CGST (INR)")+" "+register.at(3, "SGST (INR)"), "33.33 3.00 3.00")
	equal(t, "summary rows", len(summary.rows), 2)
	equal(t, "not made yet", summary.at(1, "State")+" "+summary.at(1, "Papers not made yet"), "All states 1")
	month := view.GSTByMonth[0]
	equal(t, "summary agrees with the money view", strings.Join(summary.rows[0][3:12], " "),
		strings.Join([]string{"2", month.Taxable, month.GST, "1", month.DebitNoteTaxable, month.DebitNoteGST, "1", month.CreditNoteTaxable, month.CreditNoteGST}, " "))
	for column, from := range map[string]string{"Net taxable (INR)": "Taxable (INR)", "Net CGST (INR)": "CGST (INR)", "Net SGST (INR)": "SGST (INR)", "Net IGST (INR)": "IGST (INR)", "Net total (INR)": "Total (INR)"} {
		want := decimal.Zero
		for row := range register.rows {
			amount := decimal.RequireFromString(register.at(row, from))
			if register.at(row, "Document") == "Credit note" {
				amount = amount.Neg()
			}
			want = want.Add(amount)
		}
		equal(t, column, summary.at(0, column), money(want))
	}
	documents := f.download(f.owner, ReportGSTDocuments, december)
	equal(t, "documents", strings.Join(documents.rows[0], " "), "2026-12 Invoice INV/26-27/000001 INV/26-27/000003 2 1")
	equal(t, "document kinds", len(documents.rows), 3)

	// Names need customers.read, and the download its own permission.
	plain := f.staff(constants.CPORoleAdmin)
	f.deny(plain, cpopermissions.CustomersRead)
	f.deny(plain, cpopermissions.AnalyticsRead)
	for _, name := range []string{ReportChargingSessions, ReportWalletLedger, ReportTopUps, ReportGSTRegister} {
		file := f.download(plain, name, december)
		for row := range file.rows {
			if file.at(row, "Customer") != notShown || strings.Contains(strings.Join(file.rows[row], " "), "@example.com") {
				t.Fatalf("%s shows a customer: %v", name, file.rows[row])
			}
		}
	}
	refused := func(what string, principal auth.Principal, name string, query Query, status int, code string) {
		t.Helper()
		_, err := f.service.Download(bg, principal, name, query)
		var refusal *auth.APIError
		if !errors.As(err, &refusal) || refusal.Status != status || refusal.Code != code {
			t.Errorf("%s = %v", what, err)
		}
	}
	refused("an operator", f.staff(constants.CPORoleOperator), ReportGSTRegister, december, http.StatusForbidden, "cpo_permission_denied")
	refused("an unknown report", f.owner, "salaries", december, http.StatusNotFound, "report_not_found")
	refused("a long range", f.owner, ReportGSTRegister, Query{From: "2025-01-01", To: "2026-12-01"}, http.StatusBadRequest, "range_too_long")
	f.service.maxRows = 2
	refused("too many rows", f.owner, ReportChargingSessions, december, http.StatusBadRequest, "report_too_large")
	f.service.maxRows = maxDownloadRows

	var audits []struct{ Details string }
	f.must(database.Raw(`SELECT details::text AS details FROM audit_logs WHERE cpo_id = ? AND action = ? ORDER BY created_at`, f.cpo, AuditReportDownloaded).Scan(&audits).Error)
	if len(audits) != 14 || !strings.Contains(audits[0].Details, `"report": "`) || strings.Contains(audits[0].Details, "@") {
		t.Errorf("audit rows = %d %v", len(audits), audits)
	}
}

// The file goes out whole, past the server's short write limit, and nothing
// stays on disk.
func TestServeDownloadWithPostgreSQL(t *testing.T) {
	f := newFixture(t, openDatabase(t))
	t.Setenv("TMPDIR", t.TempDir())
	charger, customer := f.charger("A", f.hub("North"), "FIXED"), f.customer("Asha", "0", ist(10, 1, 9, 0))
	f.charge(customer, charger, ist(12, 1, 9, 0), ist(12, 1, 10, 0), ist(12, 1, 10, 0), "10", "118.00")
	mux := http.NewServeMux()
	mux.HandleFunc("/{name}", func(writer http.ResponseWriter, request *http.Request) {
		if err := f.service.ServeDownload(writer, request, f.owner, request.PathValue("name"), december); err != nil {
			writer.WriteHeader(http.StatusTeapot)
		}
	})
	server := httptest.NewUnstartedServer(mux)
	server.Config.WriteTimeout = 100 * time.Millisecond
	f.service.now = func() time.Time {
		time.Sleep(300 * time.Millisecond) // a slow report
		return testNow
	}
	server.Start()
	defer server.Close()
	response, err := http.Get(server.URL + "/" + ReportChargingSessions)
	f.must(err)
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	f.must(err)
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "text/csv; charset=utf-8" || response.Header.Get("Cache-Control") != "no-store" ||
		!strings.Contains(response.Header.Get("Content-Disposition"), "charging-sessions_2026-12-01_to_2026-12-22.csv") || strings.Count(string(body), "\r\n") != 2 {
		t.Errorf("answer = %d %v %q", response.StatusCode, response.Header, body)
	}
	if response, err = http.Get(server.URL + "/none"); err != nil || response.StatusCode != http.StatusTeapot {
		t.Errorf("an unknown report: %v %v", response, err)
	}
	left, err := os.ReadDir(os.TempDir())
	if err != nil || len(left) != 0 {
		t.Errorf("left on disk: %v %v", left, err)
	}
}

func TestCellsAreSafe(t *testing.T) {
	for value, want := range map[string]string{"=1+1": "'=1+1", "+91": "'+91", "-5": "'-5", "@a": "'@a", "  =x": "'=x", "রবি": "রবি", "": "", "a=b": "a=b"} {
		equal(t, value, cell(value), want)
	}
	equal(t, "money below zero stays a number", cell(decimal.RequireFromString("-5")), "-5.00")
	for number, want := range map[int]string{999: "999", 2000: "2,000", 200000: "2,00,000", 12345678: "1,23,45,678"} {
		equal(t, "indian", indianNumber(number), want)
	}
}
