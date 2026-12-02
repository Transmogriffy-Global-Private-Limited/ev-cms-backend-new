package driverapplication

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAgeOnBirthdayBoundaries(t *testing.T) {
	birth := time.Date(2008, time.March, 1, 0, 0, 0, 0, time.UTC)
	if got := ageOn(birth, time.Date(2026, time.February, 28, 0, 0, 0, 0, time.UTC)); got != 17 {
		t.Fatalf("day before 18th birthday = %d", got)
	}
	if got := ageOn(birth, time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)); got != 18 {
		t.Fatalf("18th birthday = %d", got)
	}
}

func TestIndiaTodayUsesIST(t *testing.T) {
	// 20:00 UTC on 1 Jan is already 2 Jan in India.
	got := indiaToday(time.Date(2026, time.January, 1, 20, 0, 0, 0, time.UTC))
	if got.Day() != 2 {
		t.Fatalf("indiaToday = %v", got)
	}
}

func TestApplyDetailsValidatesAndNormalizes(t *testing.T) {
	today := time.Date(2026, time.December, 2, 0, 0, 0, 0, time.UTC)
	years := 3
	row := applicationRow{}
	err := applyDetails(&row, SaveRequest{
		LegalName: "  Ravi  ", DateOfBirth: "1990-01-31", Phone: "+919800000001",
		Address:                &AddressInput{Line1: "1 Road", Line2: "  ", City: "Kolkata", State: "West Bengal", Pincode: "700001"},
		EmergencyContact:       &EmergencyContactInput{Name: "Sita", Phone: "9800000002"},
		DrivingExperienceYears: &years,
	}, today)
	if err != nil {
		t.Fatal(err)
	}
	if *row.LegalName != "Ravi" || row.AddressLine2 != nil || len(missingFields(row)) != 0 {
		t.Fatalf("row = %+v missing=%v", row, missingFields(row))
	}
	cases := map[string]SaveRequest{
		"date_of_birth":            {DateOfBirth: "31-01-1990"},
		"underage":                 {DateOfBirth: "2009-01-01"},
		"phone":                    {Phone: "98-00"},
		"address.state":            {Address: &AddressInput{State: "Atlantis"}},
		"address.pincode":          {Address: &AddressInput{Pincode: "012345"}},
		"emergency_contact.phone":  {EmergencyContact: &EmergencyContactInput{Phone: "x"}},
		"driving_experience_years": {DrivingExperienceYears: func() *int { v := 61; return &v }()},
		"legal_name":               {LegalName: strings.Repeat("a", 256)},
	}
	for name, request := range cases {
		if err := applyDetails(&applicationRow{}, request, today); err == nil {
			t.Errorf("%s: accepted", name)
		} else {
			wantCode(t, err, "invalid_application")
		}
	}
}

func TestActionsMatchTheStateGraph(t *testing.T) {
	if got := strings.Join(driverActions(StatusActionRequired), ","); got != "SAVE,SUBMIT,WITHDRAW" {
		t.Fatalf("ACTION_REQUIRED driver actions = %s", got)
	}
	if got := len(driverActions(StatusUnderReview)); got != 0 {
		t.Fatalf("UNDER_REVIEW driver actions = %d", got)
	}
	if got := strings.Join(staffActions(StatusUnderReview), ","); got != "REQUEST_CHANGES,APPROVE,REJECT" {
		t.Fatalf("UNDER_REVIEW staff actions = %s", got)
	}
	if got := len(staffActions(StatusApproved)); got != 0 {
		t.Fatalf("APPROVED staff actions = %d", got)
	}
}

func TestCursorRoundTripAndRejectsGarbage(t *testing.T) {
	at := time.Date(2026, time.December, 2, 6, 30, 1, 123456000, time.UTC)
	id := uuid.New()
	gotAt, gotID, err := decodeCursor(encodeCursor(at, id))
	if err != nil || !gotAt.Equal(at) || gotID != id {
		t.Fatalf("round trip = %v %v %v", gotAt, gotID, err)
	}
	for _, bad := range []string{"%%%", "bm9waXBl", encodeCursor(at, id)[:10]} {
		if _, _, err := decodeCursor(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestReasonBounds(t *testing.T) {
	if _, err := normalizeReason("", true); err == nil {
		t.Fatal("empty required reason accepted")
	}
	if reason, err := normalizeReason("", false); err != nil || reason != nil {
		t.Fatalf("optional empty = %v %v", reason, err)
	}
	if _, err := normalizeReason("ok", false); err == nil {
		t.Fatal("2-byte reason accepted")
	}
	if _, err := normalizeReason(strings.Repeat("x", 1001), true); err == nil {
		t.Fatal("1001-byte reason accepted")
	}
}

func TestEscapeLike(t *testing.T) {
	if got := escapeLike(`50%_a\b`); got != `50\%\_a\\b` {
		t.Fatalf("escapeLike = %s", got)
	}
}
