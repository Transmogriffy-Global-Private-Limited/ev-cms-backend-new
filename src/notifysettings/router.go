package notifysettings

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type person struct {
	audience        notify.Audience
	cpoID, personID uuid.UUID
}

// RegisterCustomerRoutes mounts the settings screen on the customer group
// (normally /api/v1/app).
func RegisterCustomerRoutes(group *gin.RouterGroup, customers *customerauth.Service, service *Service) {
	mount(group.Group("/notification-settings", cmsmiddleware.NoStore, customers.Authenticate(), customerauth.RequireAppID()), service, func(ctx *gin.Context) (person, bool) {
		principal, ok := customerauth.CurrentPrincipal(ctx)
		return person{notify.AudienceCustomer, principal.CPOID, principal.CustomerID}, ok
	})
}

// RegisterDriverRoutes mounts it on the Driver group (normally
// /api/v1/driver).
func RegisterDriverRoutes(group *gin.RouterGroup, drivers *driverauth.Service, service *Service) {
	mount(group.Group("/notification-settings", cmsmiddleware.NoStore, drivers.Authenticate(), driverauth.RequireAppID()), service, func(ctx *gin.Context) (person, bool) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		return person{notify.AudienceDriver, principal.CPOID, principal.DriverID}, ok
	})
}

func mount(group *gin.RouterGroup, service *Service, current func(*gin.Context) (person, bool)) {
	group.GET("", func(ctx *gin.Context) {
		who, ok := current(ctx)
		if !ok {
			writeError(ctx, apiError(http.StatusUnauthorized, "unauthorized", "Authentication is required."))
			return
		}
		view, err := service.Settings(ctx.Request.Context(), who.audience, who.cpoID, who.personID)
		respond(ctx, view, err)
	})
	group.PUT("/:topic", func(ctx *gin.Context) {
		who, ok := current(ctx)
		if !ok {
			writeError(ctx, apiError(http.StatusUnauthorized, "unauthorized", "Authentication is required."))
			return
		}
		var request struct {
			Enabled *bool `json:"enabled"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil || request.Enabled == nil {
			writeError(ctx, apiError(http.StatusBadRequest, "invalid_request", "Send enabled as true or false."))
			return
		}
		view, err := service.Switch(ctx.Request.Context(), who.audience, who.cpoID, who.personID, notify.Topic(ctx.Param("topic")), *request.Enabled)
		respond(ctx, view, err)
	})
}

func respond(ctx *gin.Context, view any, err error) {
	if err != nil {
		writeError(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, view)
}

func writeError(ctx *gin.Context, err error) {
	var known *auth.APIError
	if !errors.As(err, &known) {
		known = &auth.APIError{Status: http.StatusInternalServerError, Code: "internal_error", Message: "The request could not be completed."}
	}
	cmsmiddleware.LogHandledError(ctx, "notification_settings", known.Code, known.Status, err)
	ctx.JSON(known.Status, gin.H{"error": gin.H{"code": known.Code, "message": known.Message}})
}

type ruleRequest struct {
	MaySwitchOff *bool `json:"may_switch_off"`
}

// RegisterCPORoutes mounts the 2 CPO notification-rules routes on group
// (normally /api/v1/cpo), guarded by settings.read / settings.manage.
func RegisterCPORoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(cmsmiddleware.NoStore, authService.Authenticate(), auth.RequireCPOAppID())

	read := group.Group("", auth.RequireCPOPermission(service.database, cpopermissions.SettingsRead))
	manage := group.Group("", auth.RequireCPOPermission(service.database, cpopermissions.SettingsManage))

	read.GET("/notification-rules", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, &auth.APIError{Status: http.StatusForbidden, Code: "forbidden", Message: "Access denied."})
			return
		}
		view, err := service.Rules(ctx.Request.Context(), principal)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	manage.PUT("/notification-rules/:topic", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, &auth.APIError{Status: http.StatusForbidden, Code: "forbidden", Message: "Access denied."})
			return
		}
		var req ruleRequest
		if err := ctx.ShouldBindJSON(&req); err != nil {
			writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "Invalid request body."})
			return
		}
		if req.MaySwitchOff == nil {
			writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "may_switch_off is required."})
			return
		}
		view, err := service.SetRule(ctx.Request.Context(), principal, notify.Topic(ctx.Param("topic")), *req.MaySwitchOff)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})
}
