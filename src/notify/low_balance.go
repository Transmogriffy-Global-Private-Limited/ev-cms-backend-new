package notify

import (
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// LowBalance is the wallet balance, in rupees, below which a customer is told
// to top up.
var LowBalance = decimal.NewFromInt(100)

// TellLowBalance tells the customer when a debit took the wallet from LowBalance
// or more to less. A wallet that was already low is not told again.
func (publisher *Publisher) TellLowBalance(tx *gorm.DB, wallet models.Wallet, after decimal.Decimal) error {
	if wallet.Balance.LessThan(LowBalance) || !after.LessThan(LowBalance) {
		return nil
	}
	return publisher.Publish(tx, Notice{Type: CustomerLowBalance, CPOID: wallet.CPOID, CustomerID: &wallet.CustomerID, ResourceID: wallet.ID.String(),
		Data: models.JSONB{"wallet_id": wallet.ID.String()}})
}
