package driverduty

import (
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/gin-gonic/gin"
)

// RegisterCPORoutes mounts the CPO-side CoW Driver roster, duty, and duty-policy
// routes on the CoW CPO group (normally /api/v1/cpo/cow).
func RegisterCPORoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(noStore, authService.Authenticate(), auth.RequireCPOAppID())

	driversRead := group.Group("", cow.RequirePermission(service.database, cpopermissions.CowDriversRead))
	driversManage := group.Group("", cow.RequirePermission(service.database, cpopermissions.CowDriversManage))
	driversSuspend := group.Group("", cow.RequirePermission(service.database, cpopermissions.CowDriversSuspend))
	settingsRead := group.Group("", cow.RequirePermission(service.database, cpopermissions.CowSystemSettingsRead))
	settingsManage := group.Group("", cow.RequirePermission(service.database, cpopermissions.CowSystemSettingsManage))

	driversRead.GET("/drivers", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		filter, ok := ParseRosterFilter(ctx)
		if !ok {
			return
		}
		page, err := service.ListRoster(ctx.Request.Context(), principal, filter)
		respond(ctx, page, err)
	})

	driversRead.GET("/drivers/:driver_id", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		driverID, ok := DriverIDParam(ctx)
		if !ok {
			return
		}
		detail, err := service.GetRosterDriver(ctx.Request.Context(), principal, driverID)
		respond(ctx, detail, err)
	})

	driversRead.GET("/drivers/:driver_id/duty", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		driverID, ok := DriverIDParam(ctx)
		if !ok {
			return
		}
		limit, ok := ParseLimit(ctx)
		if !ok {
			return
		}
		page, err := service.ListDriverDuty(ctx.Request.Context(), principal, driverID, limit, ctx.Query("cursor"))
		respond(ctx, page, err)
	})

	driversManage.POST("/drivers/:driver_id/end-duty", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		driverID, ok := DriverIDParam(ctx)
		if !ok {
			return
		}
		var req StaffActionRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		detail, err := service.EndDriverDuty(ctx.Request.Context(), principal, driverID, req)
		respond(ctx, detail, err)
	})

	driversSuspend.POST("/drivers/:driver_id/suspend", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		driverID, ok := DriverIDParam(ctx)
		if !ok {
			return
		}
		var req StaffActionRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		detail, err := service.SuspendDriver(ctx.Request.Context(), principal, driverID, req)
		respond(ctx, detail, err)
	})

	driversSuspend.POST("/drivers/:driver_id/reinstate", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		driverID, ok := DriverIDParam(ctx)
		if !ok {
			return
		}
		var req StaffActionRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		detail, err := service.ReinstateDriver(ctx.Request.Context(), principal, driverID, req)
		respond(ctx, detail, err)
	})

	settingsRead.GET("/duty-policy", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		policy, err := service.GetDutyPolicy(ctx.Request.Context(), principal)
		respond(ctx, policy, err)
	})

	type dutyPolicyBody struct {
		ExpectedVersion          *int64 `json:"expected_version"`
		MaxContinuousDutyMinutes *int   `json:"max_continuous_duty_minutes"`
	}
	settingsManage.POST("/duty-policy", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		var body dutyPolicyBody
		if !DecodeJSON(ctx, &body) {
			return
		}
		expected := body.ExpectedVersion
		if expected == nil {
			expected = ptr(int64(0))
		}
		policy, err := service.UpdateDutyPolicy(ctx.Request.Context(), principal, PolicyRequest{
			ExpectedVersion:          expected,
			MaxContinuousDutyMinutes: body.MaxContinuousDutyMinutes,
		})
		respond(ctx, policy, err)
	})
	settingsManage.PUT("/duty-policy", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		var body dutyPolicyBody
		if !DecodeJSON(ctx, &body) {
			return
		}
		expected := body.ExpectedVersion
		if expected == nil && service.database != nil && principal.CPOID != nil {
			var rows []policyRow
			if err := service.database.WithContext(ctx.Request.Context()).Where("cpo_id = ?", *principal.CPOID).Find(&rows).Error; err != nil {
				writeError(ctx, err)
				return
			}
			var v int64
			if len(rows) > 0 {
				v = rows[0].Version
			}
			expected = ptr(v)
		}
		policy, err := service.UpdateDutyPolicy(ctx.Request.Context(), principal, PolicyRequest{
			ExpectedVersion:          expected,
			MaxContinuousDutyMinutes: body.MaxContinuousDutyMinutes,
		})
		respond(ctx, policy, err)
	})
}
