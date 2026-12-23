package activity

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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// The fixture's companies have no van module, so every 200 here also proves
// that the log does not need it.
func TestCPOActivityLogRouteWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	f := newFixture(t)
	owner := f.staff(f.cpo, "Riya Das", constants.CPORoleOwner)
	admin := f.staff(f.cpo, "Amit Roy", constants.CPORoleAdmin)
	otherCPO := f.newCPO()
	otherOwner := f.staff(otherCPO, "Other Owner", constants.CPORoleOwner)
	now := time.Now().UTC().Truncate(time.Microsecond)
	at := func(minutes int) time.Time { return now.Add(time.Duration(minutes-60) * time.Minute) }
	customerID := uuid.New()
	signIn := f.row(f.cpo, &owner.UserID, at(1), "AUTH_LOGIN_SUCCEEDED", "AUTH_SESSION", nil, nil)
	blocked := f.row(f.cpo, &admin.UserID, at(2), "CUSTOMER_BLOCKED", "CUSTOMER", &customerID, models.JSONB{"reason": "Damaged a cable"})
	hub := f.row(f.cpo, &owner.UserID, at(3), "HUB_CREATED", "CPO", nil, models.JSONB{"name": "Park Street"})
	// Same moment as the hub, so paging needs the ID as well.
	second := f.row(f.cpo, &owner.UserID, at(3), "HUB_CREATED", "CPO", nil, models.JSONB{"name": "Salt Lake"})
	theirs := f.row(otherCPO, &otherOwner.UserID, at(4), "HUB_CREATED", "CPO", nil, models.JSONB{"name": "Theirs"})

	tokens, err := security.NewTokenManager("activity-test", "activity-test-api", 15*time.Minute, []byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	if err != nil {
		t.Fatal(err)
	}
	authService, err := auth.NewService(f.db, config.Auth{Issuer: "activity-test", Audience: "activity-test-api", AccessTTL: 15 * time.Minute,
		SessionTTL: time.Hour, RateLimitWindow: time.Minute, RateLimitMax: 100}, false, nil, tokens)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, f.log)
	login := func(staff auth.Principal) string {
		t.Helper()
		issued := time.Now().UTC()
		session := models.AuthSession{ID: uuid.New(), UserID: staff.UserID, Scope: constants.AuthScopeCPO, CPOID: staff.CPOID, Role: staff.Role,
			TokenVersion: 1, CreatedAt: issued, LastSeenAt: issued, ExpiresAt: issued.Add(time.Hour)}
		f.create(&session)
		token, _, err := tokens.Issue(issued, staff.UserID, session.ID, constants.AuthScopeCPO, staff.CPOID, staff.Role, 1)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	appID := func(cpoID uuid.UUID) string {
		t.Helper()
		var cpo models.CPO
		if err := f.db.First(&cpo, "id = ?", cpoID).Error; err != nil {
			t.Fatal(err)
		}
		return cpo.AppID
	}
	get := func(token, app, query string, status int, body any) {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/api/v1/cpo/activity-log"+query, nil)
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		request.Header.Set("X-CPO-App-ID", app)
		answer := httptest.NewRecorder()
		router.ServeHTTP(answer, request)
		if answer.Code != status || answer.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("log %q = %d %s, want %d", query, answer.Code, answer.Body.String(), status)
		}
		if body != nil {
			if err := json.Unmarshal(answer.Body.Bytes(), body); err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func(token, app, query string, want ...uuid.UUID) Page {
		t.Helper()
		var page Page
		get(token, app, query, http.StatusOK, &page)
		if len(page.Items) != len(want) {
			t.Fatalf("log %q = %d actions, want %d", query, len(page.Items), len(want))
		}
		for _, item := range page.Items {
			if !slices.Contains(want, item.ID) {
				t.Fatalf("log %q shows %q", query, item.Text)
			}
		}
		return page
	}

	token, app := login(owner), appID(f.cpo)
	get("", app, "", http.StatusUnauthorized, nil)
	get(login(f.staff(f.cpo, "Viewer", constants.CPORoleViewer)), app, "", http.StatusForbidden, nil)
	f.permission(admin, cpopermissions.ActivityRead, "DENY")
	get(login(admin), app, "", http.StatusForbidden, nil)

	read(token, app, "", blocked, hub, second)
	read(login(otherOwner), appID(otherCPO), "", theirs)
	read(token, app, "?area=SIGN_INS", signIn)
	read(token, app, "?area=SIGN_INS&area=CUSTOMERS", signIn, blocked)
	read(token, app, "?staff_id="+admin.UserID.String(), blocked)
	read(token, app, "?customer_id="+customerID.String(), blocked)
	for _, name := range []string{"charger_id", "van_id", "driver_id"} {
		read(token, app, "?"+name+"="+uuid.NewString())
	}
	// from is included, to is not.
	read(token, app, "?from="+url.QueryEscape(at(2).Format(time.RFC3339Nano))+"&to="+url.QueryEscape(at(3).Format(time.RFC3339Nano)), blocked)

	seen, query := []uuid.UUID{}, "?limit=1"
	for range 3 {
		var page Page
		get(token, app, query, http.StatusOK, &page)
		if len(page.Items) != 1 || slices.Contains(seen, page.Items[0].ID) || page.HasMore != (len(seen) < 2) {
			t.Fatalf("page %d = %+v", len(seen)+1, page)
		}
		seen = append(seen, page.Items[0].ID)
		if page.HasMore {
			query = "?limit=1&before=" + url.QueryEscape(page.NextBefore.Format(time.RFC3339Nano)) + "&before_id=" + page.NextBeforeID.String()
		}
	}
	if seen[2] != blocked {
		t.Fatalf("paged = %v", seen)
	}

	for _, bad := range []string{"?area=LOST", "?staff_id=x", "?charger_id=x", "?customer_id=x", "?van_id=x", "?driver_id=x", "?from=yesterday", "?to=x",
		"?limit=x", "?limit=101", "?before_id=" + uuid.NewString()} {
		var body struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		get(token, app, bad, http.StatusBadRequest, &body)
		if body.Error.Code != "invalid_query" {
			t.Fatalf("log %q = %q", bad, body.Error.Code)
		}
	}
}
