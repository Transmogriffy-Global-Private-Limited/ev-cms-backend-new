package roaming

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/google/uuid"
)

// HistoryPageSize is how many bookings one history page holds (decision Q19).
const HistoryPageSize = 20

// HistoryQuery is GET /api/v1/app/cow/roaming/bookings: newest first; send
// next_before and next_before_id of a page to get the one after it.
type HistoryQuery struct {
	Before   *time.Time
	BeforeID *uuid.UUID
}

// HistoryView is one page of the customer's bookings, open and closed.
type HistoryView struct {
	Items        []BookingView `json:"items"`
	HasMore      bool          `json:"has_more"`
	NextBefore   *time.Time    `json:"next_before"`
	NextBeforeID *uuid.UUID    `json:"next_before_id"`
}

var errHistoryCursor = apiError(http.StatusBadRequest, "invalid_cursor", "Send before and before_id together, from the last page.")

// ListBookings is the customer's booking history with each booking's bill.
func (service *Service) ListBookings(ctx context.Context, principal customerauth.Principal, query HistoryQuery) (HistoryView, error) {
	ctx = requireContext(ctx)
	if (query.Before == nil) != (query.BeforeID == nil) {
		return HistoryView{}, errHistoryCursor
	}
	database := service.database.WithContext(ctx)
	if err := service.customers.RequireCowCustomer(ctx, database, principal, false); err != nil {
		return HistoryView{}, err
	}
	rows := []bookingRow{}
	q := database.Where("cpo_id = ? AND customer_id = ?", principal.CPOID, principal.CustomerID)
	if query.Before != nil {
		q = q.Where("(created_at, id) < (?, ?)", query.Before.UTC(), *query.BeforeID)
	}
	if err := q.Order("created_at DESC, id DESC").Limit(HistoryPageSize + 1).Find(&rows).Error; err != nil {
		return HistoryView{}, fmt.Errorf("list bookings: %w", err)
	}
	view := HistoryView{Items: []BookingView{}, HasMore: len(rows) > HistoryPageSize}
	if view.HasMore {
		rows = rows[:HistoryPageSize]
	}
	for _, row := range rows {
		item, err := service.bookingView(database, row)
		if err != nil {
			return HistoryView{}, err
		}
		view.Items = append(view.Items, item)
	}
	if view.HasMore {
		last := rows[len(rows)-1]
		at, id := last.CreatedAt.UTC(), last.ID
		view.NextBefore, view.NextBeforeID = &at, &id
	}
	return view, nil
}

// InvoiceFile is a booking invoice PDF ready to send.
type InvoiceFile struct {
	Content io.ReadSeekCloser
	Name    string
	ModTime time.Time
}

// InvoiceOpener opens a customer's booking papers (the invoice service).
type InvoiceOpener interface {
	OpenCustomerBooking(ctx context.Context, cpoID, customerID, bookingID uuid.UUID) (io.ReadSeekCloser, string, time.Time, error)
	OpenDebitNote(ctx context.Context, cpoID uuid.UUID, customerID *uuid.UUID, ownerID, noteID uuid.UUID) (io.ReadSeekCloser, string, time.Time, error)
	OpenCreditNote(ctx context.Context, cpoID uuid.UUID, customerID *uuid.UUID, ownerID, noteID uuid.UUID) (io.ReadSeekCloser, string, time.Time, error)
}

// WithInvoices sets the booking invoice store.
func (service *Service) WithInvoices(invoices InvoiceOpener) *Service {
	service.invoices = invoices
	return service
}

var (
	errInvoiceNone = apiError(http.StatusNotFound, "invoice_not_found",
		"This booking has no invoice (nothing was paid).")
	errInvoiceNotReady = apiError(http.StatusConflict, "invoice_pending",
		"The invoice is still being prepared. Try again in a minute.")
	errInvoiceUnavailable = apiError(http.StatusConflict, "invoice_unavailable",
		"The invoice cannot be shown right now. Contact the operator.")
	errDebitNoteNone = apiError(http.StatusNotFound, "debit_note_not_found",
		"The debit note was not found.")
	errDebitNoteNotReady = apiError(http.StatusConflict, "debit_note_pending",
		"The debit note is still being prepared. Try again in a minute.")
	errDebitNoteUnavailable = apiError(http.StatusConflict, "debit_note_unavailable",
		"The debit note cannot be shown right now. Contact the operator.")
	errCreditNoteNone = apiError(http.StatusNotFound, "credit_note_not_found",
		"The credit note was not found.")
	errCreditNoteNotReady = apiError(http.StatusConflict, "credit_note_pending",
		"The credit note is still being prepared. Try again in a minute.")
	errCreditNoteUnavailable = apiError(http.StatusConflict, "credit_note_unavailable",
		"The credit note cannot be shown right now. Contact the operator.")
)

// OpenInvoice is the booking's invoice PDF (decision Q19).
func (service *Service) OpenInvoice(ctx context.Context, principal customerauth.Principal, bookingID uuid.UUID) (InvoiceFile, error) {
	ctx = requireContext(ctx)
	database := service.database.WithContext(ctx)
	if err := service.customers.RequireCowCustomer(ctx, database, principal, false); err != nil {
		return InvoiceFile{}, err
	}
	booking, err := service.loadCustomerBooking(database, principal, bookingID, false)
	if err != nil {
		return InvoiceFile{}, err
	}
	bill, err := billView(database, booking)
	if err != nil {
		return InvoiceFile{}, err
	}
	if bill == nil || bill.Invoice == nil {
		return InvoiceFile{}, errInvoiceNone
	}
	switch bill.Invoice.Status {
	case InvoicePreparing:
		return InvoiceFile{}, errInvoiceNotReady
	case InvoiceUnavailable:
		return InvoiceFile{}, errInvoiceUnavailable
	}
	if service.invoices == nil {
		return InvoiceFile{}, errInvoiceNotReady
	}
	content, name, modTime, err := service.invoices.OpenCustomerBooking(ctx, principal.CPOID, principal.CustomerID, bookingID)
	switch {
	case errors.Is(err, invoice.ErrNotReady), errors.Is(err, os.ErrNotExist):
		return InvoiceFile{}, errInvoiceNotReady
	case errors.Is(err, invoice.ErrCorrupt):
		return InvoiceFile{}, errInvoiceUnavailable
	case err != nil:
		return InvoiceFile{}, err
	}
	return InvoiceFile{Content: content, Name: name, ModTime: modTime}, nil
}

// OpenDebitNote is the PDF of one of the booking's debit notes (rule 22).
func (service *Service) OpenDebitNote(ctx context.Context, principal customerauth.Principal, bookingID, noteID uuid.UUID) (InvoiceFile, error) {
	return service.openNote(ctx, principal, bookingID, noteID, InvoiceOpener.OpenDebitNote, errDebitNoteNone, errDebitNoteNotReady, errDebitNoteUnavailable)
}

// OpenCreditNote is the PDF of one of the booking's credit notes.
func (service *Service) OpenCreditNote(ctx context.Context, principal customerauth.Principal, bookingID, noteID uuid.UUID) (InvoiceFile, error) {
	return service.openNote(ctx, principal, bookingID, noteID, InvoiceOpener.OpenCreditNote, errCreditNoteNone, errCreditNoteNotReady, errCreditNoteUnavailable)
}

type noteOpener func(invoices InvoiceOpener, ctx context.Context, cpoID uuid.UUID, customerID *uuid.UUID, ownerID, noteID uuid.UUID) (io.ReadSeekCloser, string, time.Time, error)

func (service *Service) openNote(ctx context.Context, principal customerauth.Principal, bookingID, noteID uuid.UUID, open noteOpener, none, notReady, unavailable error) (InvoiceFile, error) {
	ctx = requireContext(ctx)
	database := service.database.WithContext(ctx)
	if err := service.customers.RequireCowCustomer(ctx, database, principal, false); err != nil {
		return InvoiceFile{}, err
	}
	if _, err := service.loadCustomerBooking(database, principal, bookingID, false); err != nil {
		return InvoiceFile{}, err
	}
	if service.invoices == nil {
		return InvoiceFile{}, notReady
	}
	content, name, modTime, err := open(service.invoices, ctx, principal.CPOID, &principal.CustomerID, bookingID, noteID)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return InvoiceFile{}, none
	case errors.Is(err, invoice.ErrNotReady):
		return InvoiceFile{}, notReady
	case errors.Is(err, invoice.ErrCorrupt):
		return InvoiceFile{}, unavailable
	case err != nil:
		return InvoiceFile{}, err
	}
	return InvoiceFile{Content: content, Name: name, ModTime: modTime}, nil
}
