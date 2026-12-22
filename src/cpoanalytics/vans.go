package cpoanalytics

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletsite"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var errNoVans = apiError(http.StatusForbidden, "cow_not_enabled", "The van module is not enabled for this operator.")

// VanBookings counts the van bookings made in a range by how they went. The
// lines from Completed to Open add up to Asked. NoVan: closed at the van list
// because no van took it or the customer left. CouldNotCharge: the van came
// but no charge was possible.
type VanBookings struct {
	Asked               int64   `json:"asked"`
	Accepted            int64   `json:"accepted_by_driver"`
	AcceptedPercent     *string `json:"accepted_percent"`
	Completed           int64   `json:"completed"`
	CancelledByCustomer int64   `json:"cancelled_by_customer"`
	CancelledByOffice   int64   `json:"cancelled_by_office"`
	NoShow              int64   `json:"no_show"`
	NoVan               int64   `json:"no_van"`
	CouldNotCharge      int64   `json:"could_not_charge"`
	Open                int64   `json:"open"`
}

// VanTrips are the trips set off on for those bookings. AverageArrival is
// from the booking to the van's arrival, AverageDrive from setting off to
// arriving. KM is road distance and covers KMTrips of Trips: some maps
// providers don't allow keeping it.
type VanTrips struct {
	Trips                 int64   `json:"trips"`
	Arrived               int64   `json:"arrived"`
	AverageArrivalMinutes *string `json:"average_arrival_minutes"`
	AverageDriveMinutes   *string `json:"average_drive_minutes"`
	KM                    string  `json:"km"`
	KMTrips               int64   `json:"km_trips"`
}

// VanOffers counts offers sent to Drivers that are answered or over; a
// withdrawn offer went away before the Driver could answer.
type VanOffers struct {
	Accepted  int64 `json:"accepted"`
	Declined  int64 `json:"declined"`
	Missed    int64 `json:"missed"`
	Withdrawn int64 `json:"withdrawn"`
}

// VanDriver is one Driver's range. ChargingHours are the hours the Driver's
// van charged cars, at a booking or at its spot. DriverID and Name are nil
// for staff who may not view Drivers.
type VanDriver struct {
	DriverID        *uuid.UUID `json:"driver_id"`
	Name            *string    `json:"name"`
	DutyHours       string     `json:"duty_hours"`
	ChargingHours   string     `json:"charging_hours"`
	ChargingPercent *string    `json:"charging_percent"`
	Offers          VanOffers  `json:"offers"`
	duty, charging  decimal.Decimal
}

// VanService is the van view. Money and SpotMoney are by the day the money
// was taken, like every other view: Money for van bookings, SpotMoney for
// charges at a van parked at its spot.
type VanService struct {
	Period          Period      `json:"period"`
	Previous        Period      `json:"previous"`
	Bookings        VanBookings `json:"bookings"`
	BookingsBefore  VanBookings `json:"bookings_before"`
	Trips           VanTrips    `json:"trips"`
	Money           Money       `json:"booking_money"`
	SpotMoney       Money       `json:"spot_money"`
	Offers          VanOffers   `json:"offers"`
	DutyHours       string      `json:"duty_hours"`
	ChargingHours   string      `json:"charging_hours"`
	ChargingPercent *string     `json:"charging_percent"`
	Drivers         []VanDriver `json:"drivers"`
}

// VanService answers how the vans did, for a CPO with the van module on.
func (service *Service) VanService(ctx context.Context, principal auth.Principal, query Query) (VanService, error) {
	who, err := service.authorize(ctx, principal)
	if err != nil {
		return VanService{}, err
	}
	period, previous, err := query.resolve(service.now())
	if err != nil {
		return VanService{}, err
	}
	database := service.database.WithContext(ctx)
	var enabled bool
	if err := database.Raw(`SELECT EXISTS (SELECT 1 FROM cpo_module_entitlements WHERE cpo_id = ? AND module_key = 'cow' AND enabled)`, who.cpoID).Row().Scan(&enabled); err != nil {
		return VanService{}, fmt.Errorf("read van module: %w", err)
	}
	if !enabled {
		return VanService{}, errNoVans
	}
	result := VanService{Period: period, Previous: previous}
	if result.Bookings, err = loadVanBookings(database, who.cpoID, period); err != nil {
		return VanService{}, err
	}
	if result.BookingsBefore, err = loadVanBookings(database, who.cpoID, previous); err != nil {
		return VanService{}, err
	}
	if result.Trips, err = loadVanTrips(database, who.cpoID, period); err != nil {
		return VanService{}, err
	}
	for site, target := range map[string]*Money{walletsite.KindCowRoaming: &result.Money, walletsite.KindCowFixed: &result.SpotMoney} {
		totals, err := LoadTotals(database, who.cpoID, period.Start, period.End, Filter{Site: site})
		if err != nil {
			return VanService{}, err
		}
		*target = totals.money()
	}
	if err := service.loadDrivers(database, who, period, &result); err != nil {
		return VanService{}, err
	}
	return result, nil
}

func loadVanBookings(database *gorm.DB, cpoID uuid.UUID, period Period) (VanBookings, error) {
	var row VanBookings
	if err := database.Raw(`SELECT COUNT(*) AS asked,
            COUNT(*) FILTER (WHERE EXISTS (SELECT 1 FROM cow_roaming_booking_vans v WHERE v.cpo_id = b.cpo_id AND v.booking_id = b.id AND v.responded_at IS NOT NULL AND v.state <> 'DECLINED')) AS accepted,
            COUNT(*) FILTER (WHERE b.status = 'COMPLETED') AS completed,
            COUNT(*) FILTER (WHERE b.status = 'CANCELLED' AND b.close_reason <> 'OFFICE_CANCELLED') AS cancelled_by_customer,
            COUNT(*) FILTER (WHERE b.status = 'CANCELLED' AND b.close_reason = 'OFFICE_CANCELLED') AS cancelled_by_office,
            COUNT(*) FILTER (WHERE b.status = 'NO_SHOW') AS no_show, COUNT(*) FILTER (WHERE b.status = 'ABANDONED') AS no_van,
            COUNT(*) FILTER (WHERE b.status = 'FAILED') AS could_not_charge, COUNT(*) FILTER (WHERE b.closed_at IS NULL) AS open
        FROM cow_roaming_bookings b WHERE b.cpo_id = ? AND b.created_at >= ? AND b.created_at < ?`, cpoID, period.Start, period.End).Scan(&row).Error; err != nil {
		return VanBookings{}, fmt.Errorf("count van bookings: %w", err)
	}
	row.AcceptedPercent = share(decimal.NewFromInt(row.Accepted), decimal.NewFromInt(row.Asked))
	return row, nil
}

func loadVanTrips(database *gorm.DB, cpoID uuid.UUID, period Period) (VanTrips, error) {
	var row struct {
		Trips, Arrived, KMTrips int64
		Wait, Drive, Meters     decimal.Decimal
	}
	if err := database.Raw(`SELECT COUNT(*) AS trips, COUNT(v.arrived_at) AS arrived, COUNT(v.road_distance_meters) AS km_trips, COALESCE(SUM(v.road_distance_meters), 0) AS meters,
            COALESCE(SUM(EXTRACT(EPOCH FROM v.arrived_at - b.created_at)), 0) AS wait, COALESCE(SUM(EXTRACT(EPOCH FROM v.arrived_at - v.dispatched_at)), 0) AS drive
        FROM cow_roaming_bookings b JOIN cow_roaming_booking_vans v ON v.cpo_id = b.cpo_id AND v.booking_id = b.id
        WHERE b.cpo_id = ? AND b.created_at >= ? AND b.created_at < ? AND v.dispatched_at IS NOT NULL`, cpoID, period.Start, period.End).Scan(&row).Error; err != nil {
		return VanTrips{}, fmt.Errorf("add up van trips: %w", err)
	}
	minute := decimal.NewFromInt(60)
	return VanTrips{Trips: row.Trips, Arrived: row.Arrived, KMTrips: row.KMTrips, KM: row.Meters.Shift(-3).StringFixed(1),
		AverageArrivalMinutes: average(row.Wait.Div(minute), row.Arrived, 0), AverageDriveMinutes: average(row.Drive.Div(minute), row.Arrived, 0)}, nil
}

func (service *Service) loadDrivers(database *gorm.DB, who viewer, period Period, result *VanService) error {
	until := period.End
	if now := service.now(); now.Before(until) {
		until = now
	}
	var rows []struct {
		DriverID uuid.UUID
		Name     string
		Duty     decimal.Decimal
		Charging decimal.Decimal
		VanOffers
	}
	// Duty ends when the Driver ended it, else at its longest allowed end. A
	// charge is the Driver's who served the booking, else who had the van.
	if err := database.Raw(`WITH duty AS (
            SELECT driver_id, SUM(EXTRACT(EPOCH FROM LEAST(COALESCE(ended_at, max_end_at), ?) - GREATEST(started_at, ?))) AS seconds
            FROM cow_driver_duty_sessions WHERE cpo_id = ? AND started_at < ? AND COALESCE(ended_at, max_end_at) > ? GROUP BY 1),
        charging AS (
            SELECT COALESCE(v.driver_id, a.driver_id) AS driver_id, SUM(EXTRACT(EPOCH FROM LEAST(COALESCE(s.end_time, ?), ?) - GREATEST(s.start_time, ?))) AS seconds
            FROM charging_sessions s JOIN charging_start_intents i ON i.cpo_id = s.cpo_id AND i.id = s.start_intent_id AND i.charging_site_kind = 'COW_ZONE'
            LEFT JOIN LATERAL (SELECT van.driver_id FROM cow_roaming_booking_vans van WHERE van.cpo_id = i.cpo_id AND van.booking_id = i.roaming_booking_id AND van.unit_id = i.cow_unit_id
                AND van.responded_at IS NOT NULL AND van.state <> 'DECLINED' ORDER BY van.responded_at DESC, van.id DESC LIMIT 1) v ON true
            LEFT JOIN LATERAL (SELECT d.driver_id FROM cow_unit_driver_assignments d WHERE d.cpo_id = i.cpo_id AND d.unit_id = i.cow_unit_id
                AND d.assigned_at <= s.start_time AND (d.ended_at IS NULL OR d.ended_at > s.start_time) ORDER BY d.assigned_at DESC LIMIT 1) a ON true
            WHERE s.cpo_id = ? AND s.start_time >= ? AND s.start_time < ? AND COALESCE(s.end_time, ?) > ? GROUP BY 1),
        offers AS (
            SELECT driver_id, COUNT(*) FILTER (WHERE responded_at IS NOT NULL AND state <> 'DECLINED') AS accepted, COUNT(*) FILTER (WHERE state = 'DECLINED') AS declined,
                COUNT(*) FILTER (WHERE state = 'EXPIRED') AS missed, COUNT(*) FILTER (WHERE responded_at IS NULL AND state IN ('CANCELLED', 'ENDED')) AS withdrawn
            FROM cow_roaming_booking_vans WHERE cpo_id = ? AND offered_at >= ? AND offered_at < ? AND state <> 'OFFERED' GROUP BY 1)
        SELECT p.id AS driver_id, p.full_name AS name, COALESCE(duty.seconds, 0) AS duty, COALESCE(charging.seconds, 0) AS charging,
            COALESCE(offers.accepted, 0) AS accepted, COALESCE(offers.declined, 0) AS declined, COALESCE(offers.missed, 0) AS missed, COALESCE(offers.withdrawn, 0) AS withdrawn
        FROM cow_driver_accounts p LEFT JOIN duty ON duty.driver_id = p.id LEFT JOIN charging ON charging.driver_id = p.id LEFT JOIN offers ON offers.driver_id = p.id
        WHERE p.cpo_id = ? AND (duty.driver_id IS NOT NULL OR charging.driver_id IS NOT NULL OR offers.driver_id IS NOT NULL)`,
		until, period.Start, who.cpoID, until, period.Start,
		until, until, period.Start, who.cpoID, period.Start.Add(-longest), until, until, period.Start,
		who.cpoID, period.Start, period.End, who.cpoID).Scan(&rows).Error; err != nil {
		return fmt.Errorf("add up drivers: %w", err)
	}
	result.Drivers = []VanDriver{}
	duty, charging := decimal.Zero, decimal.Zero
	for _, row := range rows {
		driver := VanDriver{DutyHours: hours(row.Duty), ChargingHours: hours(row.Charging), ChargingPercent: share(row.Charging, row.Duty), Offers: row.VanOffers, duty: row.Duty, charging: row.Charging}
		if who.drivers {
			driver.DriverID, driver.Name = &row.DriverID, &row.Name
		}
		result.Drivers = append(result.Drivers, driver)
		duty, charging = duty.Add(row.Duty), charging.Add(row.Charging)
		result.Offers.Accepted += row.Accepted
		result.Offers.Declined += row.Declined
		result.Offers.Missed += row.Missed
		result.Offers.Withdrawn += row.Withdrawn
	}
	slices.SortFunc(result.Drivers, func(a, b VanDriver) int {
		order := cmp.Or(b.charging.Cmp(a.charging), b.duty.Cmp(a.duty))
		if order == 0 && a.Name != nil && b.Name != nil {
			return cmp.Or(strings.Compare(*a.Name, *b.Name), strings.Compare(a.DriverID.String(), b.DriverID.String()))
		}
		return order
	})
	result.DutyHours, result.ChargingHours, result.ChargingPercent = hours(duty), hours(charging), share(charging, duty)
	return nil
}
