// Package walletsite tags wallet transactions with where the money was
// spent: a hub charge, a CoW van parked at a fixed spot (FIXED) or a CoW van
// booking (ROAMING). The tag is worked out when the list is read, from facts
// the charge and the booking already keep; nothing new is stored.
//
//   - A charge debit (session_id) takes its kind from the charge's start:
//     charging_start_intents.charging_site_kind HUB, or COW_ZONE (FIXED; a
//     start under a van booking is ROAMING). A hub start names its hub in its
//     frozen tax record; a charge with no start record falls back to its
//     charger's hub.
//   - A van booking debit (roaming_booking_id, also a late-reading extra)
//     is ROAMING in the booking's Zone.
//   - Anything else (wallet top-ups, refunds, adjustments) has no tag.
//
// Ids are as recorded; names are the hub's or Zone's name now.
package walletsite

import (
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Site kinds.
const (
	KindHub        = "HUB"
	KindCowFixed   = "COW_FIXED"
	KindCowRoaming = "COW_ROAMING"
)

// Site says where one wallet transaction's money went.
type Site struct {
	Kind      string     `json:"kind"`
	HubID     *uuid.UUID `json:"hub_id"`
	HubName   *string    `json:"hub_name"`
	ZoneID    *uuid.UUID `json:"zone_id"`
	ZoneName  *string    `json:"zone_name"`
	BookingID *uuid.UUID `json:"booking_id"`
}

// Ref is the part of a wallet transaction the tag needs.
type Ref struct {
	ID               uuid.UUID
	SessionID        *uuid.UUID
	RoamingBookingID *uuid.UUID
}

const uuidPattern = `^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`

// Tags returns the tag of each transaction that has one, keyed by its id,
// with at most four queries for the whole page. cpoID must be the caller's
// server-derived CPO: rows of another CPO are never read.
func Tags(database *gorm.DB, cpoID uuid.UUID, refs []Ref) (map[uuid.UUID]Site, error) {
	result := map[uuid.UUID]Site{}
	sessionIDs, bookingIDs := []uuid.UUID{}, []uuid.UUID{}
	for _, ref := range refs {
		switch {
		case ref.RoamingBookingID != nil:
			bookingIDs = append(bookingIDs, *ref.RoamingBookingID)
		case ref.SessionID != nil:
			sessionIDs = append(sessionIDs, *ref.SessionID)
		}
	}
	type sessionRow struct {
		ID        uuid.UUID  `gorm:"column:id"`
		SiteKind  *string    `gorm:"column:site_kind"`
		ZoneID    *uuid.UUID `gorm:"column:zone_id"`
		BookingID *uuid.UUID `gorm:"column:booking_id"`
		HubID     *uuid.UUID `gorm:"column:hub_id"`
	}
	sessions := map[uuid.UUID]sessionRow{}
	if len(sessionIDs) > 0 {
		var rows []sessionRow
		if err := database.Raw(`SELECT s.id, i.charging_site_kind AS site_kind, i.cow_zone_id AS zone_id,
                COALESCE(i.roaming_booking_id, s.roaming_booking_id) AS booking_id,
                COALESCE(CASE WHEN i.tax_snapshot->>'hub_id' ~ ? THEN (i.tax_snapshot->>'hub_id')::uuid END, c.hub_id) AS hub_id
            FROM charging_sessions s
            LEFT JOIN charging_start_intents i ON i.cpo_id = s.cpo_id AND i.id = s.start_intent_id
            LEFT JOIN chargers c ON c.cpo_id = s.cpo_id AND c.id = s.charger_id
            WHERE s.cpo_id = ? AND s.id IN ?`, uuidPattern, cpoID, sessionIDs).Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("load wallet charge sites: %w", err)
		}
		for _, row := range rows {
			sessions[row.ID] = row
			if row.BookingID != nil {
				bookingIDs = append(bookingIDs, *row.BookingID)
			}
		}
	}
	bookingZones := map[uuid.UUID]uuid.UUID{}
	if len(bookingIDs) > 0 {
		var rows []struct {
			ID     uuid.UUID `gorm:"column:id"`
			ZoneID uuid.UUID `gorm:"column:zone_id"`
		}
		if err := database.Raw(`SELECT id, zone_id FROM cow_roaming_bookings WHERE cpo_id = ? AND id IN ?`, cpoID, bookingIDs).Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("load wallet booking sites: %w", err)
		}
		for _, row := range rows {
			bookingZones[row.ID] = row.ZoneID
		}
	}
	for _, ref := range refs {
		var site Site
		switch {
		case ref.RoamingBookingID != nil:
			zone, ok := bookingZones[*ref.RoamingBookingID]
			if !ok {
				continue
			}
			booking := *ref.RoamingBookingID
			site = Site{Kind: KindCowRoaming, ZoneID: &zone, BookingID: &booking}
		case ref.SessionID != nil:
			row, ok := sessions[*ref.SessionID]
			if !ok {
				continue
			}
			switch {
			case row.BookingID != nil:
				booking := *row.BookingID
				site = Site{Kind: KindCowRoaming, ZoneID: row.ZoneID, BookingID: &booking}
				if site.ZoneID == nil {
					if zone, ok := bookingZones[booking]; ok {
						site.ZoneID = &zone
					}
				}
			case row.SiteKind != nil && *row.SiteKind == "COW_ZONE":
				site = Site{Kind: KindCowFixed, ZoneID: row.ZoneID}
			case row.HubID != nil:
				site = Site{Kind: KindHub, HubID: row.HubID}
			default:
				continue
			}
		default:
			continue
		}
		result[ref.ID] = site
	}
	if err := addNames(database, cpoID, result); err != nil {
		return nil, err
	}
	return result, nil
}

func addNames(database *gorm.DB, cpoID uuid.UUID, tags map[uuid.UUID]Site) error {
	hubIDs, zoneIDs := []uuid.UUID{}, []uuid.UUID{}
	for _, site := range tags {
		if site.HubID != nil {
			hubIDs = append(hubIDs, *site.HubID)
		}
		if site.ZoneID != nil {
			zoneIDs = append(zoneIDs, *site.ZoneID)
		}
	}
	type nameRow struct {
		ID   uuid.UUID `gorm:"column:id"`
		Name string    `gorm:"column:name"`
	}
	names := map[uuid.UUID]string{}
	for _, lookup := range []struct {
		ids   []uuid.UUID
		table string
	}{{hubIDs, "hubs"}, {zoneIDs, "cow_zones"}} {
		if len(lookup.ids) == 0 {
			continue
		}
		var rows []nameRow
		if err := database.Raw(`SELECT id, name FROM `+lookup.table+` WHERE cpo_id = ? AND id IN ?`, cpoID, lookup.ids).Scan(&rows).Error; err != nil {
			return fmt.Errorf("load wallet site names: %w", err)
		}
		for _, row := range rows {
			names[row.ID] = row.Name
		}
	}
	for id, site := range tags {
		if site.HubID != nil {
			if name, ok := names[*site.HubID]; ok {
				site.HubName = &name
			}
		}
		if site.ZoneID != nil {
			if name, ok := names[*site.ZoneID]; ok {
				site.ZoneName = &name
			}
		}
		tags[id] = site
	}
	return nil
}
