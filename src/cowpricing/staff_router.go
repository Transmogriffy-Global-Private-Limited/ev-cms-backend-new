package cowpricing

import (
	"net/http"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
)

func respondStatus(ctx *gin.Context, status int, body any, err error) {
	if err != nil {
		WriteError(ctx, err)
		return
	}
	ctx.JSON(status, body)
}

func requirePrincipal(ctx *gin.Context) (auth.Principal, bool) {
	principal, ok := auth.CurrentPrincipal(ctx)
	if !ok {
		WriteError(ctx, errForbidden)
		return auth.Principal{}, false
	}
	return principal, true
}

// RegisterCPORoutes mounts the 18 CPO staff CoW Zone pricing, Roaming policy,
// and ROAMING settings routes on group (normally /api/v1/cpo/cow).
func RegisterCPORoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(cmsmiddleware.NoStore, authService.Authenticate(), auth.RequireCPOAppID())

	perm := func(p string) gin.HandlerFunc { return cow.RequirePermission(service.database, p) }

	pricingRead := group.Group("", perm(cpopermissions.CowPricingRead))
	pricingManage := group.Group("", perm(cpopermissions.CowPricingManage))
	settingsRead := group.Group("", perm(cpopermissions.CowSystemSettingsRead))
	settingsManage := group.Group("", perm(cpopermissions.CowSystemSettingsManage))

	// Price sheets & Zone readiness (7)
	pricingRead.GET("/zones/:zone_id/price-sheets", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		zoneID, ok := ZoneIDParam(ctx)
		if !ok {
			return
		}
		items, err := service.ListZonePriceSheets(ctx.Request.Context(), principal, zoneID, ParsePriceSheetFilter(ctx))
		if err != nil {
			WriteError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, gin.H{"items": items})
	})

	pricingManage.POST("/zones/:zone_id/price-sheets", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		zoneID, ok := ZoneIDParam(ctx)
		if !ok {
			return
		}
		var req CreatePriceSheetRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.CreatePriceSheet(ctx.Request.Context(), principal, zoneID, req)
		respondStatus(ctx, http.StatusCreated, view, err)
	})

	pricingRead.GET("/zones/:zone_id/pricing-readiness", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		zoneID, ok := ZoneIDParam(ctx)
		if !ok {
			return
		}
		view, err := service.GetZoneReadiness(ctx.Request.Context(), principal, zoneID)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	pricingRead.GET("/price-sheets/:sheet_id", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		sheetID, ok := SheetIDParam(ctx)
		if !ok {
			return
		}
		view, err := service.GetPriceSheet(ctx.Request.Context(), principal, sheetID)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	pricingManage.POST("/price-sheets/:sheet_id/versions", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		sheetID, ok := SheetIDParam(ctx)
		if !ok {
			return
		}
		var req PublishPriceVersionRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.PublishPriceVersion(ctx.Request.Context(), principal, sheetID, req)
		respondStatus(ctx, http.StatusCreated, view, err)
	})

	pricingRead.GET("/price-sheets/:sheet_id/versions", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		sheetID, ok := SheetIDParam(ctx)
		if !ok {
			return
		}
		limit, ok := ParseLimit(ctx)
		if !ok {
			return
		}
		page, err := service.ListPriceVersions(ctx.Request.Context(), principal, sheetID, limit, ctx.Query("cursor"))
		respondStatus(ctx, http.StatusOK, page, err)
	})

	pricingManage.POST("/price-sheets/:sheet_id/status", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		sheetID, ok := SheetIDParam(ctx)
		if !ok {
			return
		}
		var req PriceSheetStatusRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.SetPriceSheetStatus(ctx.Request.Context(), principal, sheetID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	// Roaming policies (6)
	settingsRead.GET("/roaming-policy", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		view, err := service.GetCPORoamingPolicy(ctx.Request.Context(), principal)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	settingsManage.PUT("/roaming-policy", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var req RoamingPolicyRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.PutCPORoamingPolicy(ctx.Request.Context(), principal, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	settingsRead.GET("/zones/:zone_id/roaming-policy", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		zoneID, ok := ZoneIDParam(ctx)
		if !ok {
			return
		}
		view, err := service.GetZoneRoamingPolicy(ctx.Request.Context(), principal, zoneID)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	settingsManage.PUT("/zones/:zone_id/roaming-policy", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		zoneID, ok := ZoneIDParam(ctx)
		if !ok {
			return
		}
		var req RoamingPolicyRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.PutZoneRoamingPolicy(ctx.Request.Context(), principal, zoneID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	settingsManage.POST("/zones/:zone_id/roaming-policy/status", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		zoneID, ok := ZoneIDParam(ctx)
		if !ok {
			return
		}
		var req RoamingPolicyStatusRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.SetZoneRoamingPolicyStatus(ctx.Request.Context(), principal, zoneID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	settingsRead.GET("/roaming-policies/:policy_id/versions", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		policyID, ok := PolicyIDParam(ctx)
		if !ok {
			return
		}
		limit, ok := ParseLimit(ctx)
		if !ok {
			return
		}
		page, err := service.ListRoamingPolicyVersions(ctx.Request.Context(), principal, policyID, limit, ctx.Query("cursor"))
		respondStatus(ctx, http.StatusOK, page, err)
	})

	// Roaming settings (5)
	settingsRead.GET("/roaming-settings", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		view, err := service.GetCPORoamingSettings(ctx.Request.Context(), principal)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	settingsManage.PUT("/roaming-settings", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var req RoamingSettingsRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.PutCPORoamingSettings(ctx.Request.Context(), principal, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	settingsRead.GET("/zones/:zone_id/roaming-settings", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		zoneID, ok := ZoneIDParam(ctx)
		if !ok {
			return
		}
		view, err := service.GetZoneRoamingSettings(ctx.Request.Context(), principal, zoneID)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	settingsManage.PUT("/zones/:zone_id/roaming-settings", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		zoneID, ok := ZoneIDParam(ctx)
		if !ok {
			return
		}
		var req RoamingSettingsRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.PutZoneRoamingSettings(ctx.Request.Context(), principal, zoneID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	settingsRead.GET("/roaming-settings/:settings_id/versions", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		settingsID, ok := SettingsIDParam(ctx)
		if !ok {
			return
		}
		limit, ok := ParseLimit(ctx)
		if !ok {
			return
		}
		page, err := service.ListRoamingSettingsVersions(ctx.Request.Context(), principal, settingsID, limit, ctx.Query("cursor"))
		respondStatus(ctx, http.StatusOK, page, err)
	})
}
