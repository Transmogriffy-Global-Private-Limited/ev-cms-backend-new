package cowboard

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func writeError(ctx *gin.Context, err error) {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		cmsmiddleware.LogHandledError(ctx, "cow_board", apiErr.Code, apiErr.Status, err)
		ctx.JSON(apiErr.Status, gin.H{"error": gin.H{"code": apiErr.Code, "message": apiErr.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "cow_board", "internal_error", http.StatusInternalServerError, err)
	ctx.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "internal_error", "message": "An internal error occurred."}})
}

func requirePrincipal(ctx *gin.Context) (auth.Principal, bool) {
	principal, ok := auth.CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, &auth.APIError{Status: http.StatusForbidden, Code: "forbidden", Message: "Access denied."})
		return auth.Principal{}, false
	}
	return principal, true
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

func optionalBool(ctx *gin.Context, name string) (*bool, bool) {
	raw := strings.TrimSpace(ctx.Query(name))
	if raw == "" {
		return nil, true
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_query", Message: name + " must be true or false."})
		return nil, false
	}
	return &v, true
}

func respond(ctx *gin.Context, body any, err error) {
	if err != nil {
		writeError(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, body)
}

// RegisterCPORoutes mounts the CPO CoW van-board and driver-board routes on
// group (normally /api/v1/cpo/cow).
func RegisterCPORoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(cmsmiddleware.NoStore, authService.Authenticate(), auth.RequireCPOAppID())

	perm := func(p string) gin.HandlerFunc { return cow.RequirePermission(service.database, p) }

	fleetRead := group.Group("", perm(cpopermissions.CowFleetRead))
	fleetRead.GET("/van-board", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		zoneID, ok := optionalUUID(ctx, "zone_id")
		if !ok {
			return
		}
		board, err := service.Vans(ctx.Request.Context(), principal, VanFilter{
			States: ctx.QueryArray("state"),
			ZoneID: zoneID,
			Mode:   strings.TrimSpace(ctx.Query("operating_mode")),
			Query:  strings.TrimSpace(ctx.Query("q")),
		})
		respond(ctx, board, err)
	})

	driversRead := group.Group("", perm(cpopermissions.CowDriversRead))
	driversRead.GET("/driver-board", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		zoneID, ok := optionalUUID(ctx, "zone_id")
		if !ok {
			return
		}
		onDuty, ok := optionalBool(ctx, "on_duty")
		if !ok {
			return
		}
		board, err := service.Drivers(ctx.Request.Context(), principal, DriverFilter{
			States: ctx.QueryArray("state"),
			ZoneID: zoneID,
			OnDuty: onDuty,
			Query:  strings.TrimSpace(ctx.Query("q")),
		})
		respond(ctx, board, err)
	})
}
