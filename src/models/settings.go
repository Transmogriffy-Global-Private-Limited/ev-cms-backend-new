package models

import (
	"time"

	"github.com/google/uuid"
)

type Settings struct {
	ID                     uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CPOID                  uuid.UUID `gorm:"type:uuid;not null;unique" json:"cpo_id"`
	InvoiceLogo            *string   `gorm:"type:varchar(255)" json:"invoice_logo"`
	InvoiceNote            *string   `gorm:"type:text" json:"invoice_note"`
	WalletMinBalance       int       `gorm:"not null;default:0" json:"wallet_min_balance"`
	WalletBufferMinBalance int       `gorm:"not null;default:0" json:"wallet_buffer_min_balance"`
	// StuckSessionTimeoutMinutes is how long a session may hear nothing from
	// its offline charger before CMS closes it (10 to 240, default 30).
	StuckSessionTimeoutMinutes int       `gorm:"not null;default:30" json:"stuck_session_timeout_minutes"`
	CreatedAt                  time.Time `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt                  time.Time `gorm:"not null;default:now()" json:"updated_at"`
}
