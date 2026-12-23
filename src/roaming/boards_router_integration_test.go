package roaming

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowboard"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// staffHTTP calls CPO routes the way the portal does, with a real login.
type staffHTTP struct {
	f      *fixture
	tokens *security.TokenManager
	auth   *auth.Service
	router *gin.Engine
}

func newStaffHTTP(f *fixture) *staffHTTP {
	f.t.Helper()
	gin.SetMode(gin.TestMode)
	tokens, err := security.NewTokenManager("staff-http-test", "staff-http-test-api", 15*time.Minute,
		[]byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	f.must(err)
	service, err := auth.NewService(f.database, config.Auth{Issuer: "staff-http-test", Audience: "staff-http-test-api", AccessTTL: 15 * time.Minute,
		SessionTTL: time.Hour, RateLimitWindow: time.Minute, RateLimitMax: 100}, false, nil, tokens)
	f.must(err)
	return &staffHTTP{f: f, tokens: tokens, auth: service, router: gin.New()}
}

func (h *staffHTTP) login(staff auth.Principal) string {
	h.f.t.Helper()
	now := time.Now().UTC()
	session := models.AuthSession{ID: uuid.New(), UserID: staff.UserID, Scope: constants.AuthScopeCPO, CPOID: staff.CPOID, Role: staff.Role,
		TokenVersion: 1, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}
	h.f.must(h.f.database.Create(&session).Error)
	token, _, err := h.tokens.Issue(now, staff.UserID, session.ID, constants.AuthScopeCPO, staff.CPOID, staff.Role, 1)
	h.f.must(err)
	return token
}

// get reads path, checks the status and decodes the answer into body.
func (h *staffHTTP) get(token, appID, path string, status int, body any) {
	h.f.t.Helper()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	request.Header.Set("X-CPO-App-ID", appID)
	answer := httptest.NewRecorder()
	h.router.ServeHTTP(answer, request)
	if answer.Code != status {
		h.f.t.Fatalf("GET %s = %d %s, want %d", path, answer.Code, answer.Body.String(), status)
	}
	if answer.Header().Get("Cache-Control") != "no-store" {
		h.f.t.Fatalf("GET %s may be cached", path)
	}
	if body != nil {
		if err := json.Unmarshal(answer.Body.Bytes(), body); err != nil {
			h.f.t.Fatalf("GET %s: %v", path, err)
		}
	}
}

// refused reads path and checks the status and error code.
func (h *staffHTTP) refused(token, appID, path string, status int, code string) {
	h.f.t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	h.get(token, appID, path, status, &body)
	if body.Error.Code != code {
		h.f.t.Fatalf("GET %s = %q, want %q", path, body.Error.Code, code)
	}
}

func TestCPOBoardRoutesWithPostgreSQL(t *testing.T) {
	f, other := newFixture(t), newFixture(t)
	ready := f.van(f.zone.ID, zoneLat, zoneLng, 40)
	off := f.van(f.zone.ID, zoneLat, zoneLng, 40)
	f.exec(`UPDATE cow_driver_duty_sessions SET ended_at = now(), end_reason = 'DRIVER' WHERE driver_id = ?`, off.driverID)
	alone := f.van(f.zone.ID, zoneLat, zoneLng, 40)
	f.exec(`DELETE FROM cow_unit_driver_assignments WHERE unit_id = ?`, alone.unitID)
	theirs := other.van(other.zone.ID, zoneLat, zoneLng, 40)

	h := newStaffHTTP(f)
	cowboard.RegisterCPORoutes(h.router.Group("/api/v1/cpo/cow"), h.auth, cowboard.NewService(f.database, f.fleet))
	const vansPath, driversPath = "/api/v1/cpo/cow/van-board", "/api/v1/cpo/cow/driver-board"
	owner, app := h.login(f.owner), f.cpo.AppID

	noDrivers := h.login(f.staffWithout(constants.CPORoleAdmin, cpopermissions.CowDriversRead))
	noFleet := h.login(f.staffWithout(constants.CPORoleAdmin, cpopermissions.CowFleetRead))
	h.get("", app, vansPath, http.StatusUnauthorized, nil)
	h.get("", app, driversPath, http.StatusUnauthorized, nil)
	h.refused(noFleet, app, vansPath, http.StatusForbidden, "forbidden")
	h.refused(noDrivers, app, driversPath, http.StatusForbidden, "forbidden")

	vans := func(token, app, query string, want ...uuid.UUID) cowboard.VanBoard {
		t.Helper()
		var board cowboard.VanBoard
		h.get(token, app, vansPath+query, http.StatusOK, &board)
		got := []uuid.UUID{}
		for _, item := range board.Items {
			got = append(got, item.UnitID)
		}
		if len(got) != len(want) || slices.ContainsFunc(want, func(id uuid.UUID) bool { return !slices.Contains(got, id) }) {
			t.Fatalf("van board %q = %v, want %v", query, got, want)
		}
		return board
	}
	board := vans(owner, app, "", ready.unitID, off.unitID, alone.unitID)
	if board.ReloadAfterSeconds != cowboard.ReloadAfterSeconds || board.Counts.Vans != 3 || len(board.Counts.States) != len(cowboard.VanStates) {
		t.Fatalf("van board = %+v", board)
	}
	if filtered := vans(owner, app, "?state=NO_DRIVER&state=DRIVER_OFF_DUTY", off.unitID, alone.unitID); filtered.Counts.Vans != 3 {
		t.Fatalf("a filter changed the fleet counts: %+v", filtered.Counts)
	}
	vans(owner, app, "?q="+url.QueryEscape(ready.code), ready.unitID)
	vans(owner, app, "?operating_mode=FIXED")
	vans(owner, app, "?zone_id="+f.zone.ID.String(), ready.unitID, off.unitID, alone.unitID)
	vans(owner, app, "?zone_id="+uuid.NewString())
	vans(h.login(other.owner), other.cpo.AppID, "", theirs.unitID)

	phone := func(token string) *string {
		t.Helper()
		driver := vans(token, app, "?q="+url.QueryEscape(ready.code), ready.unitID).Items[0].Driver
		if driver == nil || driver.ID != ready.driverID {
			t.Fatalf("driver = %+v", driver)
		}
		return driver.Phone
	}
	if phone(owner) == nil || phone(noDrivers) != nil {
		t.Fatal("the Driver's phone must show only with cow.drivers.read")
	}

	drivers := func(token, app, query string, want ...uuid.UUID) {
		t.Helper()
		var board cowboard.DriverBoard
		h.get(token, app, driversPath+query, http.StatusOK, &board)
		got := []uuid.UUID{}
		for _, item := range board.Items {
			got = append(got, item.ID)
		}
		if len(got) != len(want) || slices.ContainsFunc(want, func(id uuid.UUID) bool { return !slices.Contains(got, id) }) {
			t.Fatalf("driver board %q = %v, want %v", query, got, want)
		}
	}
	drivers(owner, app, "", ready.driverID, off.driverID, alone.driverID)
	drivers(owner, app, "?on_duty=false", off.driverID)
	drivers(owner, app, "?on_duty=true", ready.driverID, alone.driverID)
	drivers(owner, app, "?state=OFF_DUTY&state=ON_DUTY_NO_VAN", off.driverID, alone.driverID)
	drivers(owner, app, "?q="+url.QueryEscape(ready.code), ready.driverID)
	drivers(owner, app, "?zone_id="+f.zone.ID.String(), ready.driverID, off.driverID)
	drivers(h.login(other.owner), other.cpo.AppID, "", theirs.driverID)

	for _, path := range []string{vansPath + "?state=LOST", vansPath + "?zone_id=x", vansPath + "?operating_mode=LOST",
		driversPath + "?state=LOST", driversPath + "?zone_id=x", driversPath + "?on_duty=maybe"} {
		h.refused(owner, app, path, http.StatusBadRequest, "invalid_query")
	}

	f.exec(`UPDATE cpo_module_entitlements SET enabled = false WHERE cpo_id = ?`, f.cpo.ID)
	h.get(owner, app, vansPath, http.StatusForbidden, nil)
	h.get(owner, app, driversPath, http.StatusForbidden, nil)
}

func TestCPODriverOffersRouteWithPostgreSQL(t *testing.T) {
	f, other := newFixture(t), newFixture(t)
	van := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	theirs := other.van(other.zone.ID, zoneLat+0.012, zoneLng, 40)
	customer := f.customer("3000")
	service, c := f.tripService()
	offers := []uuid.UUID{} // newest first
	for index := range 3 {
		list := search(t, service, customer, nil)
		booking, _, err := service.CreateBooking(bg, customer.principal, uuid.NewString(), BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{van.unitID}})
		f.must(err)
		c.add(time.Second)
		if index == 0 {
			_, err = service.DeclineOffer(bg, driverOf(f, van), booking.Offers[0].OfferID, DeclineRequest{})
			f.must(err)
		}
		_, err = service.CancelBooking(bg, customer.principal, booking.ID, CancelRequest{Version: mustBooking(t, service, customer, booking.ID).Version})
		f.must(err)
		c.add(time.Second)
		offers = append([]uuid.UUID{booking.Offers[0].OfferID}, offers...)
	}

	h := newStaffHTTP(f)
	RegisterCPORoutes(h.router.Group("/api/v1/cpo/cow/roaming"), h.auth, service)
	const path = "/api/v1/cpo/cow/roaming/driver-offers"
	mine := path + "?driver_id=" + van.driverID.String()
	owner, app := h.login(f.owner), f.cpo.AppID
	read := func(url string, want ...uuid.UUID) OfficeOffersPage {
		t.Helper()
		var page OfficeOffersPage
		h.get(owner, app, url, http.StatusOK, &page)
		got := []uuid.UUID{}
		for _, item := range page.Items {
			got = append(got, item.OfferID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("GET %s = %v, want %v", url, got, want)
		}
		return page
	}

	h.get("", app, mine, http.StatusUnauthorized, nil)
	h.refused(h.login(f.staffWithout(constants.CPORoleAdmin, cpopermissions.CowJobsRead)), app, mine, http.StatusForbidden, "forbidden")
	read(mine, offers...)
	if page := read(mine+"&outcome=DECLINED", offers[2]); page.Totals.Declined != 1 || page.Totals.Withdrawn != 2 {
		t.Fatalf("totals = %+v", page.Totals)
	}
	next := mine + "&limit=1"
	for index, offer := range offers {
		page := read(next, offer)
		if page.HasMore != (index < len(offers)-1) {
			t.Fatalf("page %d has_more = %v", index+1, page.HasMore)
		}
		if page.HasMore {
			next = mine + "&limit=1&before=" + url.QueryEscape(page.NextBefore.Format(time.RFC3339Nano)) + "&before_id=" + page.NextBeforeID.String()
		}
	}

	h.refused(owner, app, path+"?driver_id="+theirs.driverID.String(), http.StatusNotFound, "driver_not_found")
	for _, bad := range []string{path, path + "?driver_id=x", mine + "&outcome=LOST", mine + "&from=yesterday", mine + "&limit=x", mine + "&limit=101",
		mine + "&before=2026-12-01T00:00:00Z"} {
		h.refused(owner, app, bad, http.StatusBadRequest, "invalid_query")
	}

	f.exec(`UPDATE cpo_module_entitlements SET enabled = false WHERE cpo_id = ?`, f.cpo.ID)
	h.get(owner, app, mine, http.StatusForbidden, nil)
}
