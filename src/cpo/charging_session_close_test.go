package cpo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestCloseChargingSessionHandlerAndService(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	cpoID := uuid.New()
	staffUserID := uuid.New()
	sessionID := uuid.New()
	role := constants.CPORoleOperator
	principal := auth.Principal{
		UserID: staffUserID,
		Scope:  constants.AuthScopeCPO,
		CPOID:  &cpoID,
		Role:   &role,
	}

	t.Run("rejects missing CPO context", func(t *testing.T) {
		_, err := (&Service{}).CloseChargingSession(context.Background(), auth.Principal{UserID: staffUserID}, sessionID, "stuck")
		var apiErr *auth.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden {
			t.Fatalf("err=%v, want 403 forbidden", err)
		}
	})

	t.Run("returns 503 when closer is not wired", func(t *testing.T) {
		_, err := (&Service{}).CloseChargingSession(context.Background(), principal, sessionID, "stuck")
		var apiErr *auth.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusServiceUnavailable || apiErr.Code != "charging_session_close_unavailable" {
			t.Fatalf("err=%v, want 503 charging_session_close_unavailable", err)
		}
	})

	t.Run("rejects unknown fields in request JSON", func(t *testing.T) {
		handler := &Handler{service: &Service{}}
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Params = gin.Params{{Key: "session_id", Value: sessionID.String()}}
		ctx.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(`{"reason":"stuck","extra":true}`))
		handler.closeChargingSession(ctx)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d, want 400; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("delegates to wired closer and returns result", func(t *testing.T) {
		closedAt := time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC)
		svc := (&Service{}).WithChargingSessionCloser(func(
			ctx context.Context,
			gotCPOID, gotStaffID, gotSessionID uuid.UUID,
			reason string,
		) (ChargingSessionCloseResult, error) {
			if gotCPOID != cpoID || gotStaffID != staffUserID || gotSessionID != sessionID || reason != "charger offline" {
				t.Fatalf("unexpected args: cpo=%s staff=%s session=%s reason=%q", gotCPOID, gotStaffID, gotSessionID, reason)
			}
			return ChargingSessionCloseResult{
				SessionID:        sessionID,
				Status:           constants.SessionStatusCompleted,
				SettlementStatus: "SETTLED",
				ClosedBy:         "CPO_STAFF",
				ClosedAt:         closedAt,
				CloseReason:      reason,
				MeterStopWh:      12500,
				TotalKWh:         "2.5000",
				TotalAmount:      "50.00",
				Currency:         "INR",
			}, nil
		})
		got, err := svc.CloseChargingSession(context.Background(), principal, sessionID, "charger offline")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("marshal result: %v", err)
		}
		var roundTrip ChargingSessionCloseResult
		if err := json.Unmarshal(raw, &roundTrip); err != nil {
			t.Fatalf("unmarshal result: %v", err)
		}
		if roundTrip.SessionID != sessionID || roundTrip.ClosedBy != "CPO_STAFF" || roundTrip.CloseReason != "charger offline" || roundTrip.MeterStopWh != 12500 {
			t.Fatalf("unexpected close result: %+v", roundTrip)
		}
	})
}

func TestOptionalStuckSessionTimeoutFormValue(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	makeCtx := func(fields map[string]string) *gin.Context {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for k, v := range fields {
			if err := writer.WriteField(k, v); err != nil {
				t.Fatalf("write field: %v", err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("close multipart: %v", err)
		}
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/", &body)
		ctx.Request.Header.Set("Content-Type", writer.FormDataContentType())
		if err := ctx.Request.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("parse multipart: %v", err)
		}
		return ctx
	}

	if got, err := optionalStuckSessionTimeoutFormValue(makeCtx(nil), "stuck_session_timeout_minutes"); err != nil || got != nil {
		t.Fatalf("absent value got=(%v,%v), want (nil,nil)", got, err)
	}

	for _, invalidVal := range []string{"", "abc", "9", "241"} {
		_, err := optionalStuckSessionTimeoutFormValue(makeCtx(map[string]string{"stuck_session_timeout_minutes": invalidVal}), "stuck_session_timeout_minutes")
		var apiErr *auth.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "invalid_stuck_session_timeout" {
			t.Fatalf("value=%q err=%v, want 400 invalid_stuck_session_timeout", invalidVal, err)
		}
	}

	for _, validVal := range []struct {
		raw  string
		want int
	}{
		{"10", 10},
		{"30", 30},
		{"240", 240},
	} {
		got, err := optionalStuckSessionTimeoutFormValue(makeCtx(map[string]string{"stuck_session_timeout_minutes": validVal.raw}), "stuck_session_timeout_minutes")
		if err != nil || got == nil || *got != validVal.want {
			t.Fatalf("value=%q got=(%v,%v), want %d", validVal.raw, got, err, validVal.want)
		}
	}

	if effectiveStuckSessionTimeoutMinutes(0) != StuckSessionTimeoutDefaultMinutes {
		t.Fatalf("effective default=%d, want %d", effectiveStuckSessionTimeoutMinutes(0), StuckSessionTimeoutDefaultMinutes)
	}
	if effectiveStuckSessionTimeoutMinutes(45) != 45 {
		t.Fatalf("effective(45)=%d, want 45", effectiveStuckSessionTimeoutMinutes(45))
	}
}

func TestToChargingSessionViewIncludesCloseWhenPresent(t *testing.T) {
	t.Parallel()

	base := models.ChargingSession{
		ID:        uuid.New(),
		Status:    constants.SessionStatusCompleted,
		Currency:  "INR",
		StartTime: time.Date(2026, 12, 8, 4, 0, 0, 0, time.UTC),
		CreatedAt: time.Date(2026, 12, 8, 4, 0, 0, 0, time.UTC),
	}
	if view := toChargingSessionView(base); view.Close != nil {
		t.Fatalf("expected nil Close when ClosedBy is nil, got %+v", view.Close)
	}

	closedBy := "CPO_STAFF"
	closedAt := time.Date(2026, 12, 8, 4, 30, 0, 0, time.UTC)
	reason := "manual close"
	actorID := uuid.New()
	timeout := 30
	lateStatus := "BILLED"
	lateMeter := int64(18000)
	lateCompleted := time.Date(2026, 12, 8, 4, 45, 0, 0, time.UTC)
	lateAmount := decimal.RequireFromString("12.5")

	base.ClosedBy = &closedBy
	base.ClosedAt = &closedAt
	base.CloseReason = &reason
	base.ClosedByActorID = &actorID
	base.CloseTimeoutMinutes = &timeout
	base.LateStatus = &lateStatus
	base.LateMeterStopWh = &lateMeter
	base.LateCompletedAt = &lateCompleted
	base.LateAmount = &lateAmount

	view := toChargingSessionView(base)
	if view.Close == nil {
		t.Fatal("expected non-nil Close")
	}
	if view.Close.ClosedBy != closedBy || !view.Close.ClosedAt.Equal(closedAt) ||
		view.Close.CloseReason == nil || *view.Close.CloseReason != reason ||
		view.Close.ClosedByActorID == nil || *view.Close.ClosedByActorID != actorID ||
		view.Close.CloseTimeoutMinutes == nil || *view.Close.CloseTimeoutMinutes != timeout ||
		view.Close.LateStatus == nil || *view.Close.LateStatus != lateStatus ||
		view.Close.LateMeterStopWh == nil || *view.Close.LateMeterStopWh != lateMeter ||
		view.Close.LateCompletedAt == nil || !view.Close.LateCompletedAt.Equal(lateCompleted) ||
		view.Close.LateAmount == nil || *view.Close.LateAmount != "12.50" {
		t.Fatalf("unexpected Close view: %+v", view.Close)
	}
}
