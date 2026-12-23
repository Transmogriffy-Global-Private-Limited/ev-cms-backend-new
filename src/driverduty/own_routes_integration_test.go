package driverduty

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverdocs"
	"github.com/google/uuid"
)

func TestExpiryMarkFollowsTheIndianDay(t *testing.T) {
	day := func(value string) *time.Time {
		at, err := time.Parse(dateLayout, value)
		if err != nil {
			t.Fatal(err)
		}
		return &at
	}
	// 19:00 UTC on 9 January is 00:30 on 10 January in India.
	now := time.Date(2027, 1, 9, 19, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		expiry *time.Time
		want   string
		days   int
	}{
		{nil, ExpiryNone, 0},
		{day("2027-01-09"), ExpiryExpired, -1},
		{day("2027-01-10"), ExpiryExpiringSoon, 0},
		{day("2027-02-09"), ExpiryExpiringSoon, 30},
		{day("2027-02-10"), ExpiryValid, 31},
	} {
		got, days := ExpiryMark(tc.expiry, now)
		if got != tc.want || (days == nil) != (tc.expiry == nil) || (days != nil && *days != tc.days) {
			t.Errorf("ExpiryMark(%v) = %s %v, want %s %d", tc.expiry, got, days, tc.want, tc.days)
		}
	}
}

func TestDriverOwnDocumentsPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant()
	admin := f.staff(tenant.cpo.ID, constants.CPORoleAdmin)
	person := func(tenant tenantFixture, id uuid.UUID) driverauth.Principal {
		return driverauth.Principal{DriverID: id, CPOID: tenant.cpo.ID, CPOAppID: tenant.cpo.AppID}
	}
	mine := must(f.service.CreateDriver(ctx, admin, CreateDriverRequest{Email: newEmail("own"), FullName: "Own Docs"}))(t)
	other := must(f.service.CreateDriver(ctx, admin, CreateDriverRequest{Email: newEmail("own2"), FullName: "Other Docs"}))(t)
	me := person(tenant, mine.Driver.ID)

	if list := must(f.service.ListOwnDocuments(ctx, me))(t); list.Documents == nil || len(list.Documents) != 0 {
		t.Fatalf("empty list = %+v", list)
	}
	_, err := f.service.OwnDocumentFile(ctx, me, uuid.New(), SideFront)
	wantCode(t, err, "driver_documents_unavailable")

	store, err := driverdocs.NewDocumentStore(t.TempDir(), "test-v1", bytes.Repeat([]byte("k"), 32))
	if err != nil {
		t.Fatal(err)
	}
	f.service.SetDocumentStore(store)
	yesterday := f.now().In(indiaZone).AddDate(0, 0, -1).Format(dateLayout)
	licence := must(f.service.UploadDriverDocument(ctx, admin, me.DriverID, UploadDriverDocumentRequest{Label: "Licence", DocType: DocPresetDrivingLicence,
		Number: "WB1220190001234", ExpiryDate: yesterday, Front: &DocumentFileInput{Content: testPNG}, Back: &DocumentFileInput{Content: testPDF}}))(t)
	theirs := must(f.service.UploadDriverDocument(ctx, admin, other.Driver.ID, UploadDriverDocumentRequest{Label: "Theirs", Front: &DocumentFileInput{Content: testPNG}}))(t)

	list := must(f.service.ListOwnDocuments(ctx, me))(t)
	if len(list.Documents) != 1 || list.Documents[0].ID != licence.ID || list.Documents[0].ExpiryStatus != ExpiryExpired ||
		list.Documents[0].DaysLeft == nil || *list.Documents[0].DaysLeft != -1 || list.Documents[0].Back == nil {
		t.Fatalf("own list = %+v", list)
	}
	raw, err := json.Marshal(list)
	if err != nil || strings.Contains(string(raw), "uploaded_by") || strings.Contains(string(raw), admin.UserID.String()) {
		t.Fatalf("own list names the uploader: %s %v", raw, err)
	}
	front := must(f.service.OwnDocumentFile(ctx, me, licence.ID, SideFront))(t)
	back := must(f.service.OwnDocumentFile(ctx, me, licence.ID, SideBack))(t)
	if !bytes.Equal(front.Content, testPNG) || !bytes.Equal(back.Content, testPDF) {
		t.Fatal("own files differ from the upload")
	}

	// Another Driver's document, the same Driver ID under another CPO, a
	// missing side and an unknown side all look the same: not found.
	stranger := person(f.tenant(), me.DriverID)
	for _, tc := range []struct {
		who  driverauth.Principal
		id   uuid.UUID
		side string
	}{{me, theirs.ID, SideFront}, {stranger, licence.ID, SideFront}, {person(tenant, other.Driver.ID), theirs.ID, SideBack}, {me, licence.ID, "middle"}} {
		_, err := f.service.OwnDocumentFile(ctx, tc.who, tc.id, tc.side)
		wantCode(t, err, "document_not_found")
	}
	if list := must(f.service.ListOwnDocuments(ctx, stranger))(t); len(list.Documents) != 0 {
		t.Fatalf("another CPO sees %+v", list)
	}

	// A suspended Driver still sees their documents.
	detail := must(f.service.GetRosterDriver(ctx, admin, me.DriverID))(t)
	must(f.service.SuspendDriver(ctx, admin, me.DriverID, StaffActionRequest{ExpectedVersion: version(detail.Version), Reason: "Papers expired"}))(t)
	if list := must(f.service.ListOwnDocuments(ctx, me))(t); len(list.Documents) != 1 {
		t.Fatalf("suspended Driver's list = %+v", list)
	}
	must(f.service.GetOwnSummary(ctx, me, "", ""))(t)
}

func TestDriverSummarySplitsShiftsAtIndianMidnightPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant()
	driver := f.driver(tenant)
	f.activate(tenant, driver)
	at := func(value string) time.Time {
		parsed, err := time.ParseInLocation("2006-01-02 15:04", value, indiaZone)
		if err != nil {
			t.Fatal(err)
		}
		return parsed.UTC()
	}
	shift := func(start, limit string, end *string) {
		var ended *time.Time
		var reason *string
		if end != nil {
			value := at(*end)
			ended, reason = &value, ptr(EndDriver)
		}
		if err := f.database.Create(&sessionRow{ID: uuid.New(), CPOID: tenant.cpo.ID, DriverID: driver.DriverID, StartedAt: at(start), MaxEndAt: at(limit),
			EndedAt: ended, EndReason: reason, CreatedAt: at(start), UpdatedAt: at(start)}).Error; err != nil {
			t.Fatal(err)
		}
	}
	f.mu.Lock()
	f.clock = at("2027-03-10 12:00")
	f.mu.Unlock()
	shift("2027-03-08 22:00", "2027-03-09 06:00", ptr("2027-03-09 02:00")) // over midnight
	shift("2027-03-09 10:00", "2027-03-09 18:00", ptr("2027-03-09 10:30")) // a second shift the same day
	shift("2027-03-10 11:15", "2027-03-10 11:45", nil)                     // open, past its automatic end

	view := must(f.service.GetOwnSummary(ctx, driver, "", ""))(t)
	if view.From != "2027-03-04" || view.To != "2027-03-10" || len(view.Days) != 7 || view.Days[0].Date != "2027-03-10" || view.Days[6].Date != "2027-03-04" {
		t.Fatalf("default range = %+v", view)
	}
	if view.Days[0].MinutesOnDuty != 30 || view.Days[1].MinutesOnDuty != 150 || view.Days[2].MinutesOnDuty != 120 || view.Total.MinutesOnDuty != 300 {
		t.Fatalf("minutes = %+v", view)
	}
	// One day cuts the shift at both midnights.
	if view := must(f.service.GetOwnSummary(ctx, driver, "2027-03-08", "2027-03-08"))(t); view.Total.MinutesOnDuty != 120 {
		t.Fatalf("one day = %+v", view)
	}
	// Another Driver has nothing; every day is still there.
	if view := must(f.service.GetOwnSummary(ctx, f.driver(tenant), "2027-02-08", "2027-03-10"))(t); len(view.Days) != 31 || view.Total != (SummaryFigures{}) {
		t.Fatalf("other Driver = %+v", view)
	}
	for _, tc := range [][3]string{
		{"2027-03-08", "", "invalid_range"}, {"08-03-2027", "2027-03-09", "invalid_range"}, {"2027-03-09", "2027-03-08", "invalid_range"},
		{"2027-03-11", "2027-03-12", "invalid_range"}, {"2027-02-07", "2027-03-10", "range_too_long"},
	} {
		_, err := f.service.GetOwnSummary(ctx, driver, tc[0], tc[1])
		wantCode(t, err, tc[2])
	}
}
