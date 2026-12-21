package support

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// A dispute is a customer support ticket that names one item of the same
// customer: a charging session, a van booking or a wallet row, with a reason.
const (
	KindDispute = "DISPUTE"
	KindGeneral = "GENERAL"

	LinkChargingSession   = "CHARGING_SESSION"
	LinkRoamingBooking    = "ROAMING_BOOKING"
	LinkWalletTransaction = "WALLET_TRANSACTION"
)

// DisputeReasons is the fixed reason list (CHECK in migration 000109).
var DisputeReasons = []string{"CHARGED_TWICE", "WRONG_AMOUNT", "FAILED_BUT_BILLED", "REFUND_NOT_RECEIVED", "OTHER"}

// DisputeLink names the disputed item on create and on every view.
type DisputeLink struct {
	Type string    `json:"type"`
	ID   uuid.UUID `json:"id"`
}

// DisputeOpenError answers a second open dispute on the same item.
type DisputeOpenError struct {
	TicketID uuid.UUID
}

func (err *DisputeOpenError) Error() string { return "dispute_already_open" }

func disputeOpenBody(err *DisputeOpenError) map[string]any {
	return map[string]any{"error": map[string]any{
		"code":           "dispute_already_open",
		"message":        "A dispute about this item is already open.",
		"open_ticket_id": err.TicketID,
	}}
}

// disputeLinkColumns is the stored form of a link (at most one is set).
type disputeLinkColumns struct {
	DisputeReason       *string
	ChargingSessionID   *uuid.UUID
	RoamingBookingID    *uuid.UUID
	WalletTransactionID *uuid.UUID
}

func (columns disputeLinkColumns) link() *DisputeLink {
	switch {
	case columns.ChargingSessionID != nil:
		return &DisputeLink{Type: LinkChargingSession, ID: *columns.ChargingSessionID}
	case columns.RoamingBookingID != nil:
		return &DisputeLink{Type: LinkRoamingBooking, ID: *columns.RoamingBookingID}
	case columns.WalletTransactionID != nil:
		return &DisputeLink{Type: LinkWalletTransaction, ID: *columns.WalletTransactionID}
	}
	return nil
}

func linkColumn(linkType string) string {
	switch linkType {
	case LinkChargingSession:
		return "charging_session_id"
	case LinkRoamingBooking:
		return "roaming_booking_id"
	case LinkWalletTransaction:
		return "wallet_transaction_id"
	}
	return ""
}

func invalidDispute() error {
	return &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_dispute", Message: "A dispute needs both link {type, id} and a dispute_reason from the list."}
}

func disputeItemNotFound() error {
	return &auth.APIError{Status: http.StatusNotFound, Code: "dispute_item_not_found", Message: "The disputed item was not found."}
}

// normalizeDispute checks the optional dispute part of a create body and
// returns the stored columns (all nil for a general ticket).
func normalizeDispute(request CreateRequest) (disputeLinkColumns, error) {
	reason := strings.ToUpper(strings.TrimSpace(request.DisputeReason))
	if request.Link == nil && reason == "" {
		return disputeLinkColumns{}, nil
	}
	if request.Link == nil || reason == "" || request.Link.ID == uuid.Nil {
		return disputeLinkColumns{}, invalidDispute()
	}
	valid := false
	for _, candidate := range DisputeReasons {
		valid = valid || candidate == reason
	}
	if !valid {
		return disputeLinkColumns{}, invalidDispute()
	}
	id := request.Link.ID
	columns := disputeLinkColumns{DisputeReason: &reason}
	switch strings.ToUpper(strings.TrimSpace(request.Link.Type)) {
	case LinkChargingSession:
		columns.ChargingSessionID = &id
	case LinkRoamingBooking:
		columns.RoamingBookingID = &id
	case LinkWalletTransaction:
		columns.WalletTransactionID = &id
	default:
		return disputeLinkColumns{}, invalidDispute()
	}
	return columns, nil
}

// requireOwnItem refuses an item that is not the customer's own in this CPO.
func requireOwnItem(tx *gorm.DB, cpoID, customerID uuid.UUID, link DisputeLink) error {
	var count int64
	var err error
	switch link.Type {
	case LinkChargingSession:
		err = tx.Table("charging_sessions").Where("id=? AND cpo_id=? AND customer_id=?", link.ID, cpoID, customerID).Count(&count).Error
	case LinkRoamingBooking:
		err = tx.Table("cow_roaming_bookings").Where("id=? AND cpo_id=? AND customer_id=?", link.ID, cpoID, customerID).Count(&count).Error
	case LinkWalletTransaction:
		err = tx.Table("wallet_transactions").Joins("JOIN wallets ON wallets.id=wallet_transactions.wallet_id AND wallets.cpo_id=wallet_transactions.cpo_id").
			Where("wallet_transactions.id=? AND wallet_transactions.cpo_id=? AND wallets.customer_id=?", link.ID, cpoID, customerID).Count(&count).Error
	default:
		return invalidDispute()
	}
	if err != nil {
		return err
	}
	if count == 0 {
		return disputeItemNotFound()
	}
	return nil
}

// openDisputeOn returns the open dispute about the item other than except,
// or uuid.Nil when there is none.
func openDisputeOn(tx *gorm.DB, link DisputeLink, except uuid.UUID) (uuid.UUID, error) {
	var rows []struct{ ID uuid.UUID }
	query := tx.Table("support_tickets").Select("id").Where(linkColumn(link.Type)+"=? AND status IN ('OPEN','IN_PROGRESS')", link.ID)
	if except != uuid.Nil {
		query = query.Where("id<>?", except)
	}
	if err := query.Limit(1).Scan(&rows).Error; err != nil {
		return uuid.Nil, err
	}
	if len(rows) == 0 {
		return uuid.Nil, nil
	}
	return rows[0].ID, nil
}

// refuseSecondOpenDispute is called before a ticket becomes open again
// (customer reply or staff reopen). A general ticket always passes.
func refuseSecondOpenDispute(tx *gorm.DB, ticketID uuid.UUID) error {
	var columns disputeLinkColumns
	if err := tx.Table("support_tickets").Select("dispute_reason,charging_session_id,roaming_booking_id,wallet_transaction_id").Where("id=?", ticketID).Scan(&columns).Error; err != nil {
		return err
	}
	link := columns.link()
	if link == nil {
		return nil
	}
	open, err := openDisputeOn(tx, *link, ticketID)
	if err != nil {
		return err
	}
	if open != uuid.Nil {
		return &DisputeOpenError{TicketID: open}
	}
	return nil
}

// isOpenDisputeViolation reports a lost race on the one-open-dispute rule.
func isOpenDisputeViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && strings.HasPrefix(pgErr.ConstraintName, "uq_support_tickets_open_dispute_")
}

// disputeRaceError turns a lost race into the same 409 as the checked path.
func (s *Service) disputeRaceError(ctx context.Context, link DisputeLink, except uuid.UUID) error {
	open, err := openDisputeOn(s.database.WithContext(ctx), link, except)
	if err != nil {
		return err
	}
	return &DisputeOpenError{TicketID: open}
}

// ticketLink reads the stored link of a ticket (nil for a general ticket).
func (s *Service) ticketLink(ctx context.Context, ticketID uuid.UUID) *DisputeLink {
	var columns disputeLinkColumns
	if err := s.database.WithContext(ctx).Table("support_tickets").Select("dispute_reason,charging_session_id,roaming_booking_id,wallet_transaction_id").Where("id=?", ticketID).Scan(&columns).Error; err != nil {
		return nil
	}
	return columns.link()
}
