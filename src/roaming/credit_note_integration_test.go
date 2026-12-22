package roaming

import (
	"net/http"
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletadjust"
	"github.com/google/uuid"
)

// refundsGetCreditNotes gives back a booking of 188.80 + 47.20 in two parts.
// Each part has its credit note, and together they take back exactly the GST
// of the invoice and its debit note.
func (f *fixture) refundsGetCreditNotes(service *Service, invoices *invoice.Service, customer testCustomer, bookingID uuid.UUID) {
	f.t.Helper()
	office := walletadjust.NewService(f.database)
	for index, amount := range []string{"100.01", "135.99"} {
		request := walletadjust.Request{Action: "CREDIT_OFFICE", Amount: amount, ReasonCategory: "CHARGE_REFUND", Note: "Van charger failed", RoamingBookingID: &bookingID}
		result, err := office.Adjust(bg, f.owner, customer.principal.CustomerID, request, uuid.NewString())
		if err != nil || result.Adjustment.GSTPaper == nil || *result.Adjustment.GSTPaper != "CREDIT_NOTE" {
			f.t.Fatalf("refund %d = %+v %v", index, result, err)
		}
	}
	for range 2 {
		if err := invoices.ReconcileCreditNotes(bg, 1000); err != nil {
			f.t.Logf("rows of other tests in the shared database: %v", err)
		}
	}
	view, err := service.GetBooking(bg, customer.principal, bookingID)
	f.must(err)
	notes := view.Bill.CreditNotes
	// 188.80 + 47.20 = 236.00: 200.00 + 36.00 GST.
	if len(notes) != 2 || notes[0].Total != "100.01" || notes[0].Taxable != "84.75" || notes[0].GST != "15.26" ||
		notes[1].Total != "135.99" || notes[1].Taxable != "115.25" || notes[1].GST != "20.74" || notes[1].Status != invoice.NoteReady {
		f.t.Fatalf("booking credit notes = %+v", notes)
	}
	file, err := service.OpenCreditNote(bg, customer.principal, bookingID, notes[0].ID)
	f.must(err)
	file.Content.Close()
	if !strings.HasPrefix(file.Name, "CN-") {
		f.t.Fatalf("credit note file = %s", file.Name)
	}
	_, err = service.OpenCreditNote(bg, customer.principal, bookingID, view.Bill.DebitNotes[0].ID)
	wantAPIError(f.t, err, http.StatusNotFound, "credit_note_not_found")
	if _, err = service.OpenCreditNote(bg, f.customer("3000").principal, bookingID, notes[0].ID); err == nil {
		f.t.Fatal("another customer opened the credit note")
	}
}
