package activity

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func writeError(ctx *gin.Context, err error) {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		cmsmiddleware.LogHandledError(ctx, "activity", apiErr.Code, apiErr.Status, err)
		ctx.JSON(apiErr.Status, gin.H{"error": gin.H{"code": apiErr.Code, "message": apiErr.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "activity", "internal_error", http.StatusInternalServerError, err)
	ctx.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "internal_error", "message": "An internal error occurred."}})
}

func optionalUUID(ctx *gin.Context, name string) (*uuid.UUID, bool) {
	raw := strings.TrimSpace(ctx.Query(name))
	if raw == "" {
		return nil, true
	}
	id, err := uuid.Parse(raw)
	if err != nil || id == uuid.Nil {
		writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_query", Message: name + " must be a valid UUID."})
		return nil, false
	}
	return &id, true
}

func optionalTime(ctx *gin.Context, name string) (*time.Time, bool) {
	raw := strings.TrimSpace(ctx.Query(name))
	if raw == "" {
		return nil, true
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_query", Message: name + " must be an RFC3339 timestamp."})
		return nil, false
	}
	utc := parsed.UTC()
	return &utc, true
}

func optionalLimit(ctx *gin.Context) (int, bool) {
	raw := strings.TrimSpace(ctx.Query("limit"))
	if raw == "" {
		return 0, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil {
		writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_query", Message: "limit must be an integer."})
		return 0, false
	}
	return limit, true
}

// RegisterCPORoutes mounts the CPO activity log route on group
// (normally /api/v1/cpo), guarded by activity.read (no CoW module guard).
func RegisterCPORoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(cmsmiddleware.NoStore, authService.Authenticate(), auth.RequireCPOAppID())

	read := group.Group("", auth.RequireCPOPermission(service.database, cpopermissions.ActivityRead))
	read.GET("/activity-log", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		from, ok := optionalTime(ctx, "from")
		if !ok {
			return
		}
		to, ok := optionalTime(ctx, "to")
		if !ok {
			return
		}
		staffID, ok := optionalUUID(ctx, "staff_id")
		if !ok {
			return
		}
		chargerID, ok := optionalUUID(ctx, "charger_id")
		if !ok {
			return
		}
		customerID, ok := optionalUUID(ctx, "customer_id")
		if !ok {
			return
		}
		vanID, ok := optionalUUID(ctx, "van_id")
		if !ok {
			return
		}
		driverID, ok := optionalUUID(ctx, "driver_id")
		if !ok {
			return
		}
		before, ok := optionalTime(ctx, "before")
		if !ok {
			return
		}
		beforeID, ok := optionalUUID(ctx, "before_id")
		if !ok {
			return
		}
		limit, ok := optionalLimit(ctx)
		if !ok {
			return
		}
		page, err := service.List(ctx.Request.Context(), principal, Query{
			From:       from,
			To:         to,
			StaffID:    staffID,
			Areas:      ctx.QueryArray("area"),
			ChargerID:  chargerID,
			CustomerID: customerID,
			VanID:      vanID,
			DriverID:   driverID,
			Before:     before,
			BeforeID:   beforeID,
			Limit:      limit,
		})
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, page)
	})
}
