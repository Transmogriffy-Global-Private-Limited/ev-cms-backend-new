package customerauth

import (
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/google/uuid"
)

// One message when a charge ends and is billed, none when the same completion
// arrives twice, and a low balance warning only when the bill crossed the line.
func TestChargeEndedMessagesWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	saved := &savedMessages{}
	h.service.WithNotifier(notify.New(operationalrealtime.New(h.db, config.Platform{EventRetention: time.Hour})).WithInbox(saved))
	told := func(customerID uuid.UUID) string {
		types := []string{}
		for _, message := range saved.messages {
			if message.CustomerID == customerID {
				types = append(types, message.Type)
			}
		}
		return strings.Join(types, ",")
	}
	for name, test := range map[string]struct {
		balance, reason, initiator string
		wh                         int64
		want                       string
	}{
		"unplugged":                {"1000.00", "Local", "", 1000, notify.CustomerChargeFinished},
		"stopped in the app":       {"1000.00", "Remote", "CUSTOMER", 1000, notify.CustomerChargeFinished},
		"their limit":              {"1000.00", "Remote", "ENERGY_LIMIT", 1000, notify.CustomerChargeFinished},
		"power loss":               {"1000.00", "PowerLoss", "", 1000, notify.CustomerChargeStopped},
		"the office":               {"1000.00", "Remote", "CPO", 1000, notify.CustomerChargeStopped},
		"nothing delivered":        {"1000.00", "Local", "", 0, notify.CustomerChargeFinished},
		"crosses the line":         {"105.00", "Local", "", 1000, notify.CustomerChargeFinished + "," + notify.CustomerLowBalance},
		"exactly the line":         {"111.80", "Local", "", 1000, notify.CustomerChargeFinished},
		"already below the line":   {"99.00", "Local", "", 1000, notify.CustomerChargeFinished},
		"crosses it with a bill 0": {"105.00", "Local", "", 0, notify.CustomerChargeFinished},
	} {
		t.Run(name, func(t *testing.T) {
			run := h.startWithBalance(time.Hour, test.balance)
			run.evidence.OCPPStopReason, run.evidence.RequestedStopInitiator = test.reason, test.initiator
			h.complete(&run, test.wh)
			h.complete(&run, test.wh)
			if got := told(run.principal.CustomerID); got != test.want {
				t.Fatalf("told %q, want %q", got, test.want)
			}
		})
	}
}

func TestUnplannedEnd(t *testing.T) {
	word := func(value string) *string { return &value }
	at := time.Now()
	for name, test := range map[string]struct {
		session models.ChargingSession
		want    string
	}{
		"closed by staff":                       {models.ChargingSession{ClosedBy: word(SessionClosedByCPOStaff)}, notify.ReasonOffice},
		"charger went silent":                   {models.ChargingSession{ClosedBy: word(SessionClosedByAutoStuck)}, notify.ReasonCharger},
		"stop accepted, end message never came": {models.ChargingSession{ClosedBy: word(SessionClosedByAutoStuck), StopAcceptedAt: &at}, ""},
		"closed by the customer":                {models.ChargingSession{ClosedBy: word(SessionClosedByCustomer)}, ""},
		"unknown reason":                        {models.ChargingSession{OCPPStopReason: word("Other")}, ""},
	} {
		if got := unplannedEnd(&test.session); got != test.want {
			t.Errorf("%s = %q, want %q", name, got, test.want)
		}
	}
}
