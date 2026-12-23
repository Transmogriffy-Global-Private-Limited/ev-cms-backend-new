package roaming

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowboard"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/liveops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// staffWithout adds a member of the fixture's CPO, with one permission taken away.
func (f *fixture) staffWithout(role constants.CPORole, deny string) auth.Principal {
	f.t.Helper()
	now := time.Now().UTC()
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "Board Staff",
		IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	f.must(f.database.Create(&user).Error)
	membership := models.CPOMembership{ID: uuid.New(), CPOID: f.cpo.ID, UserID: user.ID, Role: role, Status: constants.MembershipStatusActive, CreatedAt: now, UpdatedAt: now}
	f.must(f.database.Create(&membership).Error)
	f.must(f.database.Create(&models.CPOMembershipPermissionOverride{ID: uuid.New(), MembershipID: membership.ID, Permission: deny, Effect: "DENY",
		CreatedBy: user.ID, CreatedAt: now, UpdatedAt: now}).Error)
	cpoID := f.cpo.ID
	return auth.Principal{UserID: user.ID, Scope: constants.AuthScopeCPO, CPOID: &cpoID, Role: &role}
}

// One van and its Driver walk through a whole booking; both boards agree at
// every step.
func TestBoardsFollowABookingPostgres(t *testing.T) {
	f := newFixture(t)
	van := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	service, c, _ := f.chargingService(van)
	f.fleet.SetLiveStatus(liveops.New(f.database, config.HAL{MeterStaleAfter: time.Minute, ConnectionStaleAfter: 15 * time.Minute}))
	boards := cowboard.NewService(f.database, f.fleet)
	driver := driverOf(f, van)
	expect := func(stage, vanState, driverState string) (cowboard.VanItem, cowboard.DriverItem) {
		t.Helper()
		vans, err := boards.Vans(bg, f.owner, cowboard.VanFilter{})
		if err != nil || len(vans.Items) != 1 || vans.Items[0].State != vanState || vans.Counts.Vans != 1 || vans.Counts.States[vanState] != 1 {
			t.Fatalf("%s: van board = %+v %v, want %s", stage, vans, err, vanState)
		}
		drivers, err := boards.Drivers(bg, f.owner, cowboard.DriverFilter{})
		if err != nil || len(drivers.Items) != 1 || drivers.Items[0].State != driverState || drivers.Counts.States[driverState] != 1 {
			t.Fatalf("%s: driver board = %+v %v, want %s", stage, drivers, err, driverState)
		}
		if drivers.Items[0].Van != nil && drivers.Items[0].Van.State != vanState {
			t.Fatalf("%s: the boards disagree: %s and %s", stage, vanState, drivers.Items[0].Van.State)
		}
		return vans.Items[0], drivers.Items[0]
	}

	item, person := expect("start", cowboard.VanReady, cowboard.DriverFree)
	if item.Charger.ConnectionState != "ONLINE" || item.Driver == nil || item.Driver.Phone == nil || !item.Driver.OnDuty || item.Driver.AutoEndAt == nil ||
		item.Zone == nil || item.Zone.Name != "Central" || item.Registration == "" || item.Battery == nil || item.Battery.Percent != 40 || item.Position == nil ||
		item.Booking != nil || person.Van == nil || person.Van.Code != van.code || len(person.DocumentWarnings) != 0 {
		t.Fatalf("ready van = %+v, driver = %+v", item, person)
	}

	customer := f.customer("3000")
	list := search(t, service, customer, nil)
	booking, _, err := service.CreateBooking(bg, customer.principal, uuid.NewString(), BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{van.unitID}})
	if err != nil {
		t.Fatal(err)
	}
	item, person = expect("offered", cowboard.VanOfferWaiting, cowboard.DriverOfferWaiting)
	if item.OfferEndsAt == nil || item.StateSince == nil || item.Booking == nil || item.Booking.ID != booking.ID || person.Booking == nil {
		t.Fatalf("offer = %+v", item)
	}
	if _, err := service.AcceptOffer(bg, driver, booking.Offers[0].OfferID); err != nil {
		t.Fatal(err)
	}
	expect("accepted", cowboard.VanBookingAccepted, cowboard.DriverOnJob)
	if _, err := service.SetOff(bg, driver, booking.ID, TripRequest{}); err != nil {
		t.Fatal(err)
	}
	expect("set off", cowboard.VanOnTheWay, cowboard.DriverOnJob)
	if _, err := service.Arrived(bg, driver, booking.ID, TripRequest{Position: pos(customer.pin.Latitude, customer.pin.Longitude)}); err != nil {
		t.Fatal(err)
	}
	expect("arrived", cowboard.VanAtCustomer, cowboard.DriverOnJob)
	door := mustBooking(t, service, customer, booking.ID)
	if _, err := service.StartCharge(bg, driver, booking.ID, StartRequest{ConnectorID: f.connectorOf(van), Code: door.Code}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	session := f.materialize(booking.ID, time.Now().UTC().Add(-time.Hour))
	item, _ = expect("charging", cowboard.VanBookingCharging, cowboard.DriverOnJob)
	if item.SessionID == nil || *item.SessionID != session {
		t.Fatalf("charging van = %+v", item)
	}
	// A shift that ends in the middle of a job does not hide the job.
	f.exec(`UPDATE cow_driver_duty_sessions SET ended_at = now(), end_reason = 'DRIVER' WHERE driver_id = ?`, van.driverID)
	if _, person = expect("shift over", cowboard.VanBookingCharging, cowboard.DriverOnJob); person.OnDuty {
		t.Fatal("Driver still shown on duty")
	}
	f.endCharge(session, 10000, "EVDisconnected", time.Now().UTC().Add(-30*time.Minute))
	sweep(t, service)
	c.add(RestartWindow + time.Second)
	sweep(t, service)
	expect("closed", cowboard.VanPackingUp, cowboard.DriverOnJob)
	if _, err := service.CableStowed(bg, driver, booking.ID, TripRequest{}); err != nil {
		t.Fatal(err)
	}
	expect("stowed", cowboard.VanDriverOffDuty, cowboard.DriverOffDuty)

	f.exec(`UPDATE hal_charger_runtime SET connection_state = 'OFFLINE' WHERE cms_charger_id = ?`, van.charger)
	f.exec(`UPDATE cow_unit_telemetry SET battery_percent = 10, battery_kwh = battery_capacity_kwh / 10 WHERE unit_id = ? AND battery_percent IS NOT NULL`, van.unitID)
	if vans, err := boards.Vans(bg, f.owner, cowboard.VanFilter{}); err != nil || vans.Counts.ChargerOffline != 1 || vans.Counts.LowBattery != 1 {
		t.Fatalf("flags = %+v %v", vans.Counts, err)
	}
	f.exec(`UPDATE cow_units SET status = 'MAINTENANCE', status_reason = 'Tyres' WHERE id = ?`, van.unitID)
	if item, _ = expect("maintenance", cowboard.VanMaintenance, cowboard.DriverOffDuty); item.StatusReason == nil || *item.StatusReason != "Tyres" {
		t.Fatalf("maintenance = %+v", item)
	}
}

func TestBoardsStatesFiltersAndAccessPostgres(t *testing.T) {
	f := newFixture(t)
	ready := f.van(f.zone.ID, zoneLat, zoneLng, 40)
	old := f.van(f.zone.ID, zoneLat, zoneLng, 40)
	f.exec(`UPDATE cow_unit_telemetry SET observed_at = observed_at - interval '2 hours', recorded_at = recorded_at - interval '2 hours' WHERE unit_id = ?`, old.unitID)
	alone := f.van(f.zone.ID, zoneLat, zoneLng, 40)
	f.exec(`DELETE FROM cow_unit_driver_assignments WHERE unit_id = ?`, alone.unitID)
	f.exec(`UPDATE cow_driver_workforce SET status = 'SUSPENDED', suspended_at = now(), suspended_by_user_id = ?, suspension_reason = 'Papers' WHERE driver_id = ?`, f.owner.UserID, old.driverID)
	india := time.Now().In(time.FixedZone("IST", 5*3600+30*60))
	for label, days := range map[string]int{"Licence": -1, "Permit": 10, "Badge": 200} {
		f.exec(`INSERT INTO cow_driver_labelled_documents (id, cpo_id, driver_id, label, expiry_date, encryption_key_id, front_file_id, front_content_type, front_size_bytes, front_sha256, front_storage_key, uploaded_by_user_id, created_at)
            VALUES (?, ?, ?, ?, ?, 'k', ?, 'image/png', 10, repeat('a', 64), ?, ?, now())`, uuid.New(), f.cpo.ID, ready.driverID, label, india.AddDate(0, 0, days).Format("2006-01-02"), uuid.New(), uuid.NewString(), f.owner.UserID)
	}
	boards := cowboard.NewService(f.database, f.fleet)

	vans, err := boards.Vans(bg, f.owner, cowboard.VanFilter{})
	if err != nil || len(vans.Items) != 3 || vans.Items[0].State != cowboard.VanReady || vans.Items[1].State != cowboard.VanDriverOffDuty || vans.Items[2].State != cowboard.VanNoDriver ||
		len(vans.Counts.States) != len(cowboard.VanStates) {
		t.Fatalf("vans = %+v %v", vans, err)
	}
	f.exec(`UPDATE cow_driver_workforce SET status = 'ACTIVE', suspended_at = NULL, suspended_by_user_id = NULL, suspension_reason = NULL WHERE driver_id = ?`, old.driverID)
	vans, _ = boards.Vans(bg, f.owner, cowboard.VanFilter{States: []string{cowboard.VanNotReady}})
	if len(vans.Items) != 1 || vans.Items[0].Code != old.code || vans.Items[0].Reason == nil || *vans.Items[0].Reason != cowfleet.RoamingReasonPositionStale || vans.Counts.Vans != 3 {
		t.Fatalf("not ready = %+v", vans)
	}
	elsewhere := uuid.New()
	for _, tc := range []struct {
		filter cowboard.VanFilter
		want   int
	}{{cowboard.VanFilter{ZoneID: &f.zone.ID}, 3}, {cowboard.VanFilter{ZoneID: &elsewhere}, 0}, {cowboard.VanFilter{Mode: "FIXED"}, 0}, {cowboard.VanFilter{Mode: "ROAMING"}, 3},
		{cowboard.VanFilter{Query: " van-01"}, 1}, {cowboard.VanFilter{Query: "ravi"}, 2}} {
		if got, err := boards.Vans(bg, f.owner, tc.filter); err != nil || len(got.Items) != tc.want || got.Counts.Vans != 3 {
			t.Fatalf("%+v = %d vans %v, want %d", tc.filter, len(got.Items), err, tc.want)
		}
	}

	drivers, err := boards.Drivers(bg, f.owner, cowboard.DriverFilter{})
	if err != nil || drivers.Counts.Drivers != 3 || drivers.Counts.OnDuty != 3 || drivers.Counts.DocumentWarnings != 1 ||
		drivers.Counts.States[cowboard.DriverNoVan] != 1 || drivers.Counts.States[cowboard.DriverFree] != 2 {
		t.Fatalf("drivers = %+v %v", drivers, err)
	}
	for _, item := range drivers.Items {
		if item.ID == ready.driverID && (len(item.DocumentWarnings) != 2 || item.DocumentWarnings[0].Label != "Licence" || item.DocumentWarnings[0].DaysLeft != -1 || item.DocumentWarnings[1].DaysLeft != 10) {
			t.Fatalf("warnings = %+v", item.DocumentWarnings)
		}
	}
	off := false
	if got, _ := boards.Drivers(bg, f.owner, cowboard.DriverFilter{OnDuty: &off}); len(got.Items) != 0 {
		t.Fatalf("off duty = %+v", got.Items)
	}
	if got, _ := boards.Drivers(bg, f.owner, cowboard.DriverFilter{Query: ready.code}); len(got.Items) != 1 || got.Items[0].ID != ready.driverID {
		t.Fatalf("by van code = %+v", got.Items)
	}

	_, err = boards.Vans(bg, f.owner, cowboard.VanFilter{States: []string{"LOST"}})
	wantStaffError(t, err, 400, "invalid_query")
	_, err = boards.Drivers(bg, f.owner, cowboard.DriverFilter{States: []string{"LOST"}})
	wantStaffError(t, err, 400, "invalid_query")
	_, err = boards.Vans(bg, f.staffWithout(constants.CPORoleAdmin, cpopermissions.CowFleetRead), cowboard.VanFilter{})
	wantStaffError(t, err, 403, "forbidden")
	noDrivers := f.staffWithout(constants.CPORoleAdmin, cpopermissions.CowDriversRead)
	_, err = boards.Drivers(bg, noDrivers, cowboard.DriverFilter{})
	wantStaffError(t, err, 403, "forbidden")
	if got, err := boards.Vans(bg, noDrivers, cowboard.VanFilter{}); err != nil || got.Items[0].Driver == nil || got.Items[0].Driver.Phone != nil {
		t.Fatalf("phone shown without cow.drivers.read: %+v %v", got.Items, err)
	}
	other := newFixture(t)
	if got, err := boards.Vans(bg, other.owner, cowboard.VanFilter{}); err != nil || len(got.Items) != 0 {
		t.Fatalf("another CPO sees %+v %v", got.Items, err)
	}
	if got, err := boards.Drivers(bg, other.owner, cowboard.DriverFilter{}); err != nil || len(got.Items) != 0 {
		t.Fatalf("another CPO sees %+v %v", got.Items, err)
	}
}

// A bigger fleet never means more queries.
func TestBoardsReadABigFleetWithTheSameQueriesPostgres(t *testing.T) {
	f := newFixture(t)
	f.van(f.zone.ID, zoneLat, zoneLng, 40)
	var queries atomic.Int64
	counted := f.database.Session(&gorm.Session{NewDB: true})
	f.must(counted.Callback().Query().After("gorm:query").Register("test:count_query", func(*gorm.DB) { queries.Add(1) }))
	f.must(counted.Callback().Row().After("gorm:row").Register("test:count_row", func(*gorm.DB) { queries.Add(1) }))
	boards := cowboard.NewService(f.database, f.fleet)
	measure := func(want int) (int64, time.Duration) {
		t.Helper()
		queries.Store(0)
		started := time.Now()
		vans, err := boards.Vans(bg, f.owner, cowboard.VanFilter{})
		if err != nil || len(vans.Items) != want {
			t.Fatalf("%d vans, want %d: %v", len(vans.Items), want, err)
		}
		if drivers, err := boards.Drivers(bg, f.owner, cowboard.DriverFilter{}); err != nil || len(drivers.Items) != want {
			t.Fatalf("%d drivers, want %d: %v", len(drivers.Items), want, err)
		}
		return queries.Load(), time.Since(started)
	}
	one, _ := measure(1)
	for range 199 {
		f.van(f.zone.ID, zoneLat, zoneLng, 40)
	}
	many, took := measure(200)
	t.Logf("%d queries for 1 van, %d for 200 vans, both boards in %s", one, many, took)
	if one == 0 || many != one {
		t.Fatalf("queries grew from %d to %d", one, many)
	}
	if took > 3*time.Second {
		t.Fatalf("both boards took %s for 200 vans", took)
	}
}
