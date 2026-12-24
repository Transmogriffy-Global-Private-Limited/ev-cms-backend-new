package roaming

import (
	"errors"
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Why the office is told about a booked van's charger.
const (
	chargerNoConnection     = "NO_CONNECTION"
	chargerDriverSaysBroken = "DRIVER_SAYS_NOT_WORKING"
)

// sweepChargerOffline warns the Driver and the office, once per loss of
// connection, when the charger of a booked van has been offline for 5 minutes
// and the van has not arrived yet. The booking itself does not change: the
// Driver can still fix the charger on the way, and the office can still give
// the booking to another van or cancel it free.
//
// Where the CPO lets chargers go offline, a lost connection is normal and
// warns nobody. There the office is told when the Driver says the charger does
// not work, once until the Driver says it works again.
func (service *Service) sweepChargerOffline(database *gorm.DB, now time.Time) (int, error) {
	var rows []struct {
		BookingID uuid.UUID  `gorm:"column:booking_id"`
		CPOID     uuid.UUID  `gorm:"column:cpo_id"`
		ZoneID    uuid.UUID  `gorm:"column:zone_id"`
		UnitID    uuid.UUID  `gorm:"column:unit_id"`
		ChargerID uuid.UUID  `gorm:"column:charger_id"`
		ToldSince *time.Time `gorm:"column:told_since"`
	}
	if err := database.Raw(`SELECT b.id AS booking_id, b.cpo_id, b.zone_id, v.unit_id, u.charger_id, v.charger_offline_told_since AS told_since FROM cow_roaming_bookings b
        JOIN cow_roaming_booking_vans v ON v.cpo_id = b.cpo_id AND v.booking_id = b.id AND v.state = 'ACCEPTED'
        JOIN cow_units u ON u.cpo_id = v.cpo_id AND u.id = v.unit_id
        WHERE b.status IN ? AND b.closed_at IS NULL`, []string{StatusAccepted, StatusEnRoute}).Scan(&rows).Error; err != nil {
		return 0, fmt.Errorf("load vans on their way: %w", err)
	}
	type zoneKey struct{ cpoID, zoneID uuid.UUID }
	var failures []error
	mayGoOffline := map[zoneKey]bool{}
	connected, answered := map[uuid.UUID][]uuid.UUID{}, map[uuid.UUID][]uuid.UUID{}
	for _, row := range rows {
		key := zoneKey{row.CPOID, row.ZoneID}
		if _, ok := mayGoOffline[key]; !ok {
			settings, err := cowpricing.LoadRoamingSettings(database, row.CPOID, row.ZoneID)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			mayGoOffline[key] = settings.ChargersCanGoOffline
		}
		if mayGoOffline[key] {
			answered[row.CPOID] = append(answered[row.CPOID], row.UnitID)
		} else {
			connected[row.CPOID] = append(connected[row.CPOID], row.ChargerID)
		}
	}
	lost, broken := map[uuid.UUID]time.Time{}, map[uuid.UUID]time.Time{}
	for cpoID, chargers := range connected {
		offline, err := cowfleet.OfflineChargers(database, cpoID, chargers, now)
		failures = append(failures, err)
		for chargerID, since := range offline {
			// A charger that never connected has no loss to report.
			if since != nil {
				lost[chargerID] = *since
			}
		}
	}
	for cpoID, units := range answered {
		answers, err := cowfleet.ChargerAnswers(database, cpoID, units, now)
		failures = append(failures, err)
		for unitID, answer := range answers {
			if answer.NotWorkingSince != nil {
				broken[unitID] = *answer.NotWorkingSince
			}
		}
	}
	told := 0
	for _, row := range rows {
		since, tell := lost[row.ChargerID]
		reason := chargerNoConnection
		if mayGoOffline[zoneKey{row.CPOID, row.ZoneID}] {
			since, tell = broken[row.UnitID]
			reason = chargerDriverSaysBroken
		}
		if !tell || (row.ToldSince != nil && row.ToldSince.Equal(since)) {
			continue
		}
		done, err := service.tellChargerOffline(database, row.CPOID, row.BookingID, row.ChargerID, reason, since, now)
		if err != nil {
			failures = append(failures, fmt.Errorf("offline charger of booking %s: %w", row.BookingID, err))
		}
		if done {
			told++
		}
	}
	return told, errors.Join(failures...)
}

func (service *Service) tellChargerOffline(database *gorm.DB, cpoID, bookingID, chargerID uuid.UUID, reason string, since, now time.Time) (bool, error) {
	done := false
	err := database.Transaction(func(tx *gorm.DB) error {
		if err := lockCPO(tx, cpoID); err != nil {
			return err
		}
		booking, ok, err := loadBooking(tx, cpoID, bookingID, true)
		if err != nil || !ok || !booking.open() || (booking.Status != StatusAccepted && booking.Status != StatusEnRoute) {
			return err
		}
		van, ok, err := acceptedVan(tx, booking, true)
		if err != nil || !ok || (van.ChargerOfflineToldSince != nil && van.ChargerOfflineToldSince.Equal(since)) {
			return err
		}
		// The booking may have moved to another van since the look.
		var same int64
		if err := tx.Table("cow_units").Where("cpo_id = ? AND id = ? AND charger_id = ?", cpoID, van.UnitID, chargerID).Count(&same).Error; err != nil || same == 0 {
			return err
		}
		if err := tx.Model(&vanRow{}).Where("cpo_id = ? AND id = ?", cpoID, van.ID).
			Updates(map[string]any{"charger_offline_told_since": since, "updated_at": now}).Error; err != nil {
			return fmt.Errorf("remember offline alert: %w", err)
		}
		if reason == chargerNoConnection {
			if err := service.tellDriver(tx, booking, van.DriverID, notify.DriverBookingChargerOffline, van.ID); err != nil {
				return err
			}
		}
		done = true
		return service.notifier.Publish(tx, notify.Notice{Type: notify.OfficeBookingChargerOffline, CPOID: cpoID, ResourceID: booking.ID.String(),
			Data: models.JSONB{"booking_id": booking.ID.String(), "status": booking.Status, "unit_id": van.UnitID.String(), "driver_id": van.DriverID.String(),
				"charger_id": chargerID.String(), "reason": reason, "offline_since": since.UTC().Format(time.RFC3339)}})
	})
	return done && err == nil, err
}
