package cowfleet

import (
	"net/http"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/gin-gonic/gin"
)

func noStore(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("Pragma", "no-cache")
	ctx.Next()
}

func respondStatus(ctx *gin.Context, status int, body any, err error) {
	if err != nil {
		WriteError(ctx, err)
		return
	}
	ctx.JSON(status, body)
}

// RegisterCPORoutes mounts the 36 CPO staff CoW fleet, Zone, telemetry, FIXED-duty,
// fixed-spot, and driver-assignment routes on group (normally /api/v1/cpo/cow).
func RegisterCPORoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(noStore, authService.Authenticate(), auth.RequireCPOAppID())

	perm := func(p string) gin.HandlerFunc { return cow.RequirePermission(service.database, p) }

	zones := group.Group("/zones")
	zonesRead := zones.Group("", perm(cpopermissions.CowSystemSettingsRead))
	zonesManage := zones.Group("", perm(cpopermissions.CowSystemSettingsManage))
	zoneLookup := group.Group("", perm(cpopermissions.CowSystemSettingsRead))

	vehicles := group.Group("/vehicles")
	vehiclesRead := vehicles.Group("", perm(cpopermissions.CowFleetRead))
	vehiclesManage := vehicles.Group("", perm(cpopermissions.CowFleetManage))
	vehiclesMaintenance := vehicles.Group("", perm(cpopermissions.CowFleetMaintenance))

	pairableRead := group.Group("", perm(cpopermissions.CowFleetRead))

	units := group.Group("/units")
	unitsRead := units.Group("", perm(cpopermissions.CowFleetRead))
	unitsManage := units.Group("", perm(cpopermissions.CowFleetManage))
	unitsMaintenance := units.Group("", perm(cpopermissions.CowFleetMaintenance))
	unitsAssign := units.Group("", perm(cpopermissions.CowFleetAssign))

	telemetryRead := group.Group("/telemetry", perm(cpopermissions.CowFleetRead))
	fixedUnitsRead := group.Group("/fixed-units", perm(cpopermissions.CowFleetRead))
	driversRead := group.Group("/drivers", perm(cpopermissions.CowFleetRead))

	// Zones (7)
	zonesRead.GET("", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		filter, ok := ParseZoneFilter(ctx)
		if !ok {
			return
		}
		page, err := service.ListZones(ctx.Request.Context(), principal, filter)
		respondStatus(ctx, http.StatusOK, page, err)
	})

	zonesManage.POST("", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		var req ZoneRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.CreateZone(ctx.Request.Context(), principal, req)
		respondStatus(ctx, http.StatusCreated, view, err)
	})

	zoneLookup.GET("/zone-lookup", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		lat, lon := ParsePoint(ctx)
		lookup, err := service.LookupZone(ctx.Request.Context(), principal, lat, lon)
		respondStatus(ctx, http.StatusOK, lookup, err)
	})

	zonesRead.GET("/:zone_id", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		zoneID, ok := ZoneIDParam(ctx)
		if !ok {
			return
		}
		view, err := service.GetZone(ctx.Request.Context(), principal, zoneID)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	zonesManage.PUT("/:zone_id", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		zoneID, ok := ZoneIDParam(ctx)
		if !ok {
			return
		}
		var req ZoneRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.UpdateZone(ctx.Request.Context(), principal, zoneID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	zonesManage.POST("/:zone_id/status", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		zoneID, ok := ZoneIDParam(ctx)
		if !ok {
			return
		}
		var req ZoneStatusRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.SetZoneStatus(ctx.Request.Context(), principal, zoneID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	zonesRead.GET("/:zone_id/versions", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		zoneID, ok := ZoneIDParam(ctx)
		if !ok {
			return
		}
		limit, ok := ParseLimit(ctx)
		if !ok {
			return
		}
		page, err := service.ListZoneVersions(ctx.Request.Context(), principal, zoneID, limit, ctx.Query("cursor"))
		respondStatus(ctx, http.StatusOK, page, err)
	})

	// Vehicles (6)
	vehiclesRead.GET("", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		filter, ok := ParseVehicleFilter(ctx)
		if !ok {
			return
		}
		page, err := service.ListVehicles(ctx.Request.Context(), principal, filter)
		respondStatus(ctx, http.StatusOK, page, err)
	})

	vehiclesManage.POST("", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		var req VehicleRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.CreateVehicle(ctx.Request.Context(), principal, req)
		respondStatus(ctx, http.StatusCreated, view, err)
	})

	vehiclesRead.GET("/:vehicle_id", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		vehicleID, ok := VehicleIDParam(ctx)
		if !ok {
			return
		}
		view, err := service.GetVehicle(ctx.Request.Context(), principal, vehicleID)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	vehiclesManage.PUT("/:vehicle_id", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		vehicleID, ok := VehicleIDParam(ctx)
		if !ok {
			return
		}
		var req VehicleRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.UpdateVehicle(ctx.Request.Context(), principal, vehicleID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	vehiclesMaintenance.POST("/:vehicle_id/status", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		vehicleID, ok := VehicleIDParam(ctx)
		if !ok {
			return
		}
		var req StatusRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.SetVehicleStatus(ctx.Request.Context(), principal, vehicleID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	vehiclesManage.POST("/:vehicle_id/retire", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		vehicleID, ok := VehicleIDParam(ctx)
		if !ok {
			return
		}
		var req StatusRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.RetireVehicle(ctx.Request.Context(), principal, vehicleID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	// Pairable Chargers (1)
	pairableRead.GET("/pairable-chargers", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		includePaired, ok := optionalBool(ctx, "include_paired")
		if !ok {
			return
		}
		limit, ok := ParseLimit(ctx)
		if !ok {
			return
		}
		page, err := service.ListPairableChargersWithFilter(ctx.Request.Context(), principal, PairableChargerFilter{
			Query:         ctx.Query("q"),
			IncludePaired: includePaired != nil && *includePaired,
			Limit:         limit,
			Cursor:        ctx.Query("cursor"),
		})
		respondStatus(ctx, http.StatusOK, page, err)
	})

	pairableRead.GET("/paired-chargers", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		limit, ok := ParseLimit(ctx)
		if !ok {
			return
		}
		page, err := service.ListPairedChargers(ctx.Request.Context(), principal, ctx.Query("q"), limit, ctx.Query("cursor"))
		respondStatus(ctx, http.StatusOK, page, err)
	})

	// Units (9)
	unitsRead.GET("", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		filter, ok := ParseUnitFilter(ctx)
		if !ok {
			return
		}
		page, err := service.ListUnits(ctx.Request.Context(), principal, filter)
		respondStatus(ctx, http.StatusOK, page, err)
	})

	unitsManage.POST("", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		var req UnitRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.CreateUnit(ctx.Request.Context(), principal, req)
		respondStatus(ctx, http.StatusCreated, view, err)
	})

	unitsRead.GET("/:unit_id", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		view, err := service.GetUnit(ctx.Request.Context(), principal, unitID)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	unitsManage.PUT("/:unit_id", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		var req UnitRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.UpdateUnit(ctx.Request.Context(), principal, unitID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	unitsRead.GET("/:unit_id/history", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		limit, ok := ParseLimit(ctx)
		if !ok {
			return
		}
		page, err := service.ListUnitHistory(ctx.Request.Context(), principal, unitID, limit, ctx.Query("cursor"))
		respondStatus(ctx, http.StatusOK, page, err)
	})

	unitsMaintenance.POST("/:unit_id/status", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		var req StatusRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.SetUnitStatus(ctx.Request.Context(), principal, unitID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	unitsManage.POST("/:unit_id/retire", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		var req StatusRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.RetireUnit(ctx.Request.Context(), principal, unitID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	unitsAssign.POST("/:unit_id/assign-zone", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		var req UnitZoneRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.AssignUnitZone(ctx.Request.Context(), principal, unitID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	unitsAssign.POST("/:unit_id/unassign-zone", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		var req StatusRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.UnassignUnitZone(ctx.Request.Context(), principal, unitID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	// Telemetry (4)
	unitsMaintenance.POST("/:unit_id/telemetry", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		var req TelemetryRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.RecordUnitTelemetry(ctx.Request.Context(), principal, unitID, req)
		respondStatus(ctx, http.StatusCreated, view, err)
	})

	unitsRead.GET("/:unit_id/telemetry", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		view, err := service.GetUnitTelemetry(ctx.Request.Context(), principal, unitID)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	unitsRead.GET("/:unit_id/telemetry/history", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		filter, ok := ParseTelemetryHistoryFilter(ctx)
		if !ok {
			return
		}
		page, err := service.ListUnitTelemetryHistory(ctx.Request.Context(), principal, unitID, filter)
		respondStatus(ctx, http.StatusOK, page, err)
	})

	telemetryRead.GET("", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		filter, ok := ParseFleetTelemetryFilter(ctx)
		if !ok {
			return
		}
		page, err := service.ListFleetTelemetry(ctx.Request.Context(), principal, filter)
		respondStatus(ctx, http.StatusOK, page, err)
	})

	// Fixed duty & spots (3)
	fixedUnitsRead.GET("", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		filter, ok := ParseFixedDutyFilter(ctx)
		if !ok {
			return
		}
		page, err := service.ListFixedDutyUnits(ctx.Request.Context(), principal, filter)
		respondStatus(ctx, http.StatusOK, page, err)
	})

	unitsMaintenance.PUT("/:unit_id/fixed-spot", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		var req FixedSpotRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.SetUnitFixedSpotByStaff(ctx.Request.Context(), principal, unitID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	unitsMaintenance.POST("/:unit_id/fixed-spot/clear", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		var req FixedSpotClearRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.ClearUnitFixedSpotByStaff(ctx.Request.Context(), principal, unitID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	// Driver assignment (5)
	unitsAssign.POST("/:unit_id/driver", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		var req AssignDriverRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.AssignUnitDriver(ctx.Request.Context(), principal, unitID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	unitsAssign.POST("/:unit_id/driver/unassign", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		var req UnassignDriverRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		view, err := service.UnassignUnitDriver(ctx.Request.Context(), principal, unitID, req)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	unitsRead.GET("/:unit_id/driver", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		view, err := service.GetUnitDriver(ctx.Request.Context(), principal, unitID)
		respondStatus(ctx, http.StatusOK, view, err)
	})

	unitsRead.GET("/:unit_id/driver/history", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
			return
		}
		unitID, ok := UnitIDParam(ctx)
		if !ok {
			return
		}
		limit, ok := ParseLimit(ctx)
		if !ok {
			return
		}
		page, err := service.ListUnitDriverHistory(ctx.Request.Context(), principal, unitID, AssignmentHistoryFilter{Limit: limit, Cursor: ctx.Query("cursor")})
		respondStatus(ctx, http.StatusOK, page, err)
	})

	driversRead.GET("/:driver_id/units/history", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errForbidden)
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
		page, err := service.ListDriverUnitHistory(ctx.Request.Context(), principal, driverID, AssignmentHistoryFilter{Limit: limit, Cursor: ctx.Query("cursor")})
		respondStatus(ctx, http.StatusOK, page, err)
	})
}
