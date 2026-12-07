package customerauth

import (
	"slices"
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
)

// TestCowUnitBusyMatchesConnectorOccupancy keeps cowfleet's 409 unit_busy
// check (ADR 0018 rule 2) in step with the connector occupancy rule used by
// the charging start: whatever stops a new start on a connector must also
// make its CoW Unit busy, and a finished session never does.
func TestCowUnitBusyMatchesConnectorOccupancy(t *testing.T) {
	intents := make([]string, 0, len(chargingStartActiveStatuses))
	for _, status := range chargingStartActiveStatuses {
		intents = append(intents, string(status))
	}
	if !slices.Equal(intents, cowfleet.BusyStartIntentStatuses) {
		t.Fatalf("cowfleet.BusyStartIntentStatuses = %v, want the charging start's %v", cowfleet.BusyStartIntentStatuses, intents)
	}
	for _, status := range chargingSessionOccupancyStatuses {
		if !slices.Contains(cowfleet.BusySessionStatuses, string(status)) {
			t.Fatalf("occupying session status %s is missing from cowfleet.BusySessionStatuses %v", status, cowfleet.BusySessionStatuses)
		}
	}
	for _, status := range cowfleet.BusySessionStatuses {
		session := constants.SessionStatus(status)
		if !session.Valid() || session == constants.SessionStatusCompleted || session == constants.SessionStatusFailed {
			t.Fatalf("cowfleet.BusySessionStatuses holds %q, which is not an unfinished session status", status)
		}
	}
}
