package roaming

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Customer action while charging: stop the running charge (the app's normal
// charging stop route, with charging.session_id).
const ActionStopCharge = "stop_charge"

// RunningCharge is the charge running under the booking now.
type RunningCharge struct {
	SessionID uuid.UUID `json:"session_id"`
	Status    string    `json:"status"`
	StartedAt time.Time `json:"started_at"`
	EnergyWh  int64     `json:"energy_wh"`
}

// ChargingView is the booking's charging, for the customer and the Driver.
// DeliveredWh counts every charge under the booking; EnergyLeftWh is what a
// restart may still deliver (0 once the budget is used up).
type ChargingView struct {
	Running      *RunningCharge `json:"running"`
	Starting     bool           `json:"starting"`
	Charges      int            `json:"charges"`
	DeliveredWh  int64          `json:"delivered_wh"`
	EnergyLeftWh int64          `json:"energy_left_wh"`
	FailedStarts int            `json:"failed_starts"`
	RestartUntil *time.Time     `json:"restart_until"`
	StoppedBy    *string        `json:"stopped_by"`
	StopReason   *string        `json:"stop_reason"`
}

// DriverConnector is a connector on the van's charger.
type DriverConnector struct {
	ConnectorID     uuid.UUID `json:"connector_id"`
	ConnectorNumber int       `json:"connector_number"`
	ConnectorType   string    `json:"connector_type"`
	FitsCar         bool      `json:"fits_car"`
}

// DriverCharging is what the Driver needs at the van: the connectors, whether
// the customer's code is needed (and locked until when), the charge and,
// after the close, when the van is freed without a "cable stowed" tap.
type DriverCharging struct {
	ChargingView
	Connectors      []DriverConnector `json:"connectors"`
	CodeNeeded      bool              `json:"code_needed"`
	CodeLockedUntil *time.Time        `json:"code_locked_until"`
	StopNote        *string           `json:"stop_note"`
	FreedAt         *time.Time        `json:"freed_at"`
}

// chargingView is nil before the van is at the door.
func chargingView(tx *gorm.DB, booking bookingRow, van vanRow) (*ChargingView, chargeFacts, error) {
	facts := chargeFacts{}
	if booking.Status != StatusArrived && booking.Status != StatusCharging && booking.ClosedAt == nil {
		return nil, facts, nil
	}
	facts, err := loadChargeFacts(tx, booking)
	if err != nil {
		return nil, facts, err
	}
	if booking.Status == StatusArrived && !facts.started() && facts.failedStarts == 0 && !facts.startInFlight {
		return nil, facts, nil
	}
	if booking.ClosedAt != nil && !facts.started() {
		return nil, facts, nil
	}
	view := &ChargingView{Starting: facts.startInFlight, Charges: len(facts.sessions), DeliveredWh: facts.deliveredWh,
		FailedStarts: facts.failedStarts, RestartUntil: utcPointer(booking.RestartUntil), StoppedBy: booking.StoppedBy, StopReason: booking.StopReason}
	if facts.running != nil {
		view.Running = &RunningCharge{SessionID: facts.running.ID, Status: facts.running.Status, StartedAt: facts.running.StartTime.UTC(),
			EnergyWh: facts.running.deliveredWh()}
	}
	if booking.open() && booking.StoppedBy == nil {
		t, err := vanTerms(tx, booking, van)
		if err != nil {
			return nil, facts, err
		}
		if view.EnergyLeftWh, err = energyLeftWh(tx, booking, van, t, facts); err != nil {
			return nil, facts, err
		}
	}
	return view, facts, nil
}

// vanConnectors lists the connectors on the van's charger; FitsCar compares
// the connector type with the car's (case and spaces ignored).
func vanConnectors(tx *gorm.DB, van vanRow, carTypes []string) ([]DriverConnector, error) {
	var rows []struct {
		ID     uuid.UUID `gorm:"column:id"`
		Number int       `gorm:"column:connector_number"`
		Type   string    `gorm:"column:connector_type"`
	}
	if err := tx.Raw(`SELECT c.id, c.connector_number, c.connector_type FROM connectors c JOIN cow_units u ON u.cpo_id = c.cpo_id AND u.charger_id = c.charger_id
        WHERE c.cpo_id = ? AND u.id = ? ORDER BY c.connector_number, c.id`, van.CPOID, van.UnitID).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load van connectors: %w", err)
	}
	fits := map[string]bool{}
	for _, kind := range carTypes {
		fits[connectorKey(kind)] = true
	}
	out := make([]DriverConnector, 0, len(rows))
	for _, row := range rows {
		out = append(out, DriverConnector{ConnectorID: row.ID, ConnectorNumber: row.Number, ConnectorType: row.Type, FitsCar: fits[connectorKey(row.Type)]})
	}
	return out, nil
}

func connectorKey(kind string) string {
	key := make([]rune, 0, len(kind))
	for _, r := range kind {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			key = append(key, r)
		case r >= 'A' && r <= 'Z':
			key = append(key, r+'a'-'A')
		}
	}
	return string(key)
}

// driverCharging is the Driver's charging part of the job (nil before the
// van is at the door).
func driverCharging(tx *gorm.DB, booking bookingRow, van vanRow, carTypes []string, now time.Time) (*DriverCharging, error) {
	if booking.open() && booking.Status != StatusArrived && booking.Status != StatusCharging {
		return nil, nil
	}
	view, _, err := chargingView(tx, booking, van)
	if err != nil {
		return nil, err
	}
	out := &DriverCharging{Connectors: []DriverConnector{}}
	if view != nil {
		out.ChargingView = *view
	}
	out.StopNote = booking.StopNote
	if booking.open() {
		if out.Connectors, err = vanConnectors(tx, van, carTypes); err != nil {
			return nil, err
		}
		out.CodeNeeded = booking.Status == StatusArrived
		if booking.CodeLockedUntil != nil && now.Before(*booking.CodeLockedUntil) {
			locked := booking.CodeLockedUntil.UTC()
			out.CodeLockedUntil = &locked
		}
	} else if booking.ClosedAt != nil {
		freed := booking.ClosedAt.Add(StowWait).UTC()
		out.FreedAt = &freed
	}
	return out, nil
}

// driverJobActions is what the Driver may tap now.
func driverJobActions(booking bookingRow, charging *DriverCharging) []string {
	if !booking.open() {
		return []string{DriverCableStowed}
	}
	switch booking.Status {
	case StatusArrived:
		actions := []string{DriverStart, DriverNoShow, DriverCannotCharge, DriverRelease}
		if charging != nil && charging.Starting {
			return []string{}
		}
		return actions
	case StatusCharging:
		if charging == nil {
			return []string{}
		}
		if charging.Running != nil {
			return []string{DriverStop}
		}
		if charging.Starting {
			return []string{}
		}
		actions := []string{}
		if booking.StoppedBy == nil && charging.EnergyLeftWh > 0 {
			actions = append(actions, DriverStart)
		}
		if charging.Charges > 0 && booking.StoppedBy == nil {
			actions = append(actions, DriverFinish)
		}
		return actions
	}
	return driverActions(booking.Status)
}
