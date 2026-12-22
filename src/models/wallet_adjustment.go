package models

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// WalletAdjustment is one office credit or correction of a customer wallet
// (migration 000110). Its wallet row is WalletTransactionID; Note is internal
// to the CPO staff. A refund or billing mistake names its bill (a charge or a
// van booking) and the GST paper it gets (migration 000114).
type WalletAdjustment struct {
	ID                  uuid.UUID       `gorm:"type:uuid;primaryKey"`
	CPOID               uuid.UUID       `gorm:"type:uuid;not null"`
	CustomerID          uuid.UUID       `gorm:"type:uuid;not null"`
	WalletID            uuid.UUID       `gorm:"type:uuid;not null"`
	WalletTransactionID uuid.UUID       `gorm:"type:uuid;not null"`
	Action              string          `gorm:"type:varchar(20);not null"`
	Direction           string          `gorm:"type:varchar(10);not null"`
	Amount              decimal.Decimal `gorm:"type:numeric(14,2);not null"`
	ReasonCategory      string          `gorm:"type:varchar(40);not null"`
	Note                string          `gorm:"type:varchar(500);not null"`
	SupportTicketID     *uuid.UUID      `gorm:"type:uuid"`
	ChargingSessionID   *uuid.UUID      `gorm:"type:uuid"`
	RoamingBookingID    *uuid.UUID      `gorm:"type:uuid"`
	GSTPaper            *string         `gorm:"column:gst_paper;type:varchar(20)"`
	CreatedByUserID     uuid.UUID       `gorm:"type:uuid;not null"`
	CreatedAt           time.Time       `gorm:"not null"`
}

func (WalletAdjustment) TableName() string { return "wallet_adjustments" }
