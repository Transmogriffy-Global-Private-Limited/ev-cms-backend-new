package cowfleet

// Helpers for the CPO staff route handlers (written by the CPO API team).
// This file mounts no routes.

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const maxRequestBytes = 32 << 10

// WriteError renders an error from this package in the CMS error envelope
// {"error":{"code","message"}}. Anything that is not an *auth.APIError is a
// 500 internal_error and its text is never sent.
func WriteError(ctx *gin.Context, err error) {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		cmsmiddleware.LogHandledError(ctx, "cow_fleet", apiErr.Code, apiErr.Status, err)
		ctx.JSON(apiErr.Status, gin.H{"error": gin.H{"code": apiErr.Code, "message": apiErr.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "cow_fleet", "internal_error", http.StatusInternalServerError, err)
	ctx.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "internal_error", "message": "The request could not be completed."}})
}

// DecodeJSON reads exactly one JSON object (at most 32 KiB, no unknown
// fields) into destination. It writes 400 invalid_request and returns false
// otherwise.
func DecodeJSON(ctx *gin.Context, destination any) bool {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, maxRequestBytes)
	decoder := json.NewDecoder(ctx.Request.Body)
	decoder.DisallowUnknownFields()
	err := decoder.Decode(destination)
	if err == nil {
		if extra := decoder.Decode(&struct{}{}); !errors.Is(extra, io.EOF) {
			err = errors.New("request body must contain one JSON object")
		}
	}
	if err != nil {
		message := "The request body is invalid."
		if strings.Contains(err.Error(), "http: request body too large") {
			message = "The request body is too large."
		}
		WriteError(ctx, apiError(http.StatusBadRequest, "invalid_request", message))
		return false
	}
	return true
}

// ZoneIDParam, VehicleIDParam and UnitIDParam read the :zone_id, :vehicle_id
// and :unit_id path parameters. A value that is not a UUID answers the same
// 404 as a record of another CPO.
func ZoneIDParam(ctx *gin.Context) (uuid.UUID, bool) { return idParam(ctx, "zone_id", errZoneNotFound) }

func VehicleIDParam(ctx *gin.Context) (uuid.UUID, bool) {
	return idParam(ctx, "vehicle_id", errVehicleNotFound)
}

func UnitIDParam(ctx *gin.Context) (uuid.UUID, bool) { return idParam(ctx, "unit_id", errUnitNotFound) }

// DriverIDParam reads the :driver_id path parameter; a value that is not a
// UUID answers 404 driver_not_found.
func DriverIDParam(ctx *gin.Context) (uuid.UUID, bool) {
	return idParam(ctx, "driver_id", errAssignDriverNotFound)
}

func idParam(ctx *gin.Context, name string, notFound error) (uuid.UUID, bool) {
	id, err := uuid.Parse(ctx.Param(name))
	if err != nil || id == uuid.Nil {
		WriteError(ctx, notFound)
		return uuid.Nil, false
	}
	return id, true
}

// ParseLimit reads the optional limit query parameter; 400 invalid_limit when
// it is not an integer (the range is checked by the service).
func ParseLimit(ctx *gin.Context) (int, bool) {
	raw := ctx.Query("limit")
	if raw == "" {
		return 0, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		WriteError(ctx, errLimit)
		return 0, false
	}
	return value, true
}

func statuses(ctx *gin.Context) []string {
	var values []string
	for _, raw := range ctx.QueryArray("status") {
		for _, status := range strings.Split(raw, ",") {
			if status = strings.TrimSpace(status); status != "" {
				values = append(values, status)
			}
		}
	}
	return values
}

func optionalBool(ctx *gin.Context, name string) (*bool, bool) {
	raw, ok := ctx.GetQuery(name)
	if !ok {
		return nil, true
	}
	if raw != "true" && raw != "false" {
		WriteError(ctx, apiError(http.StatusBadRequest, "invalid_"+name, name+" must be true or false."))
		return nil, false
	}
	value := raw == "true"
	return &value, true
}

// ParseZoneFilter reads status (repeatable or comma-separated), q, limit, cursor.
func ParseZoneFilter(ctx *gin.Context) (ZoneFilter, bool) {
	limit, ok := ParseLimit(ctx)
	if !ok {
		return ZoneFilter{}, false
	}
	return ZoneFilter{Statuses: statuses(ctx), Query: ctx.Query("q"), Limit: limit, Cursor: ctx.Query("cursor")}, true
}

// ParseVehicleFilter reads status, q, in_unit (true or false), limit, cursor.
func ParseVehicleFilter(ctx *gin.Context) (VehicleFilter, bool) {
	inUnit, ok := optionalBool(ctx, "in_unit")
	if !ok {
		return VehicleFilter{}, false
	}
	limit, ok := ParseLimit(ctx)
	if !ok {
		return VehicleFilter{}, false
	}
	return VehicleFilter{Statuses: statuses(ctx), Query: ctx.Query("q"), InUnit: inUnit, Limit: limit, Cursor: ctx.Query("cursor")}, true
}

// ParseUnitFilter reads status, zone_id, in_zone, operating_mode, q, limit,
// cursor. A zone_id that is not a UUID answers 400 invalid_zone_id.
func ParseUnitFilter(ctx *gin.Context) (UnitFilter, bool) {
	filter := UnitFilter{Statuses: statuses(ctx), OperatingMode: ctx.Query("operating_mode"), Query: ctx.Query("q"), Cursor: ctx.Query("cursor")}
	if raw, ok := ctx.GetQuery("zone_id"); ok {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil {
			WriteError(ctx, apiError(http.StatusBadRequest, "invalid_zone_id", "zone_id must be a UUID."))
			return UnitFilter{}, false
		}
		filter.ZoneID = &id
	}
	inZone, ok := optionalBool(ctx, "in_zone")
	if !ok {
		return UnitFilter{}, false
	}
	filter.InZone = inZone
	if filter.Limit, ok = ParseLimit(ctx); !ok {
		return UnitFilter{}, false
	}
	return filter, true
}

// ParsePoint reads the latitude and longitude query parameters for
// LookupZone. A missing or non-numeric value is passed on as nil and the
// service answers 400 invalid_point.
func ParsePoint(ctx *gin.Context) (*float64, *float64) {
	parse := func(name string) *float64 {
		value, err := strconv.ParseFloat(ctx.Query(name), 64)
		if err != nil {
			return nil
		}
		return &value
	}
	return parse("latitude"), parse("longitude")
}

func optionalTime(ctx *gin.Context, name string) (*time.Time, bool) {
	raw, ok := ctx.GetQuery(name)
	if !ok {
		return nil, true
	}
	value, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		WriteError(ctx, apiError(http.StatusBadRequest, "invalid_"+name, name+" must be an RFC 3339 time, for example 2026-12-03T10:00:00+05:30."))
		return nil, false
	}
	return &value, true
}

// ParseTelemetryHistoryFilter reads kind (POSITION or BATTERY), from, to
// (RFC 3339), limit, cursor for ListUnitTelemetryHistory.
func ParseTelemetryHistoryFilter(ctx *gin.Context) (TelemetryHistoryFilter, bool) {
	filter := TelemetryHistoryFilter{Kind: ctx.Query("kind"), Cursor: ctx.Query("cursor")}
	var ok bool
	if filter.From, ok = optionalTime(ctx, "from"); !ok {
		return TelemetryHistoryFilter{}, false
	}
	if filter.To, ok = optionalTime(ctx, "to"); !ok {
		return TelemetryHistoryFilter{}, false
	}
	if filter.Limit, ok = ParseLimit(ctx); !ok {
		return TelemetryHistoryFilter{}, false
	}
	return filter, true
}

// ParseFleetTelemetryFilter reads status, zone_id, needs_update, low_battery,
// q, limit, cursor for ListFleetTelemetry. A zone_id that is not a UUID
// answers 400 invalid_zone_id.
func ParseFleetTelemetryFilter(ctx *gin.Context) (FleetTelemetryFilter, bool) {
	filter := FleetTelemetryFilter{Statuses: statuses(ctx), Query: ctx.Query("q"), Cursor: ctx.Query("cursor")}
	if raw, ok := ctx.GetQuery("zone_id"); ok {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil {
			WriteError(ctx, apiError(http.StatusBadRequest, "invalid_zone_id", "zone_id must be a UUID."))
			return FleetTelemetryFilter{}, false
		}
		filter.ZoneID = &id
	}
	var ok bool
	if filter.NeedsUpdate, ok = optionalBool(ctx, "needs_update"); !ok {
		return FleetTelemetryFilter{}, false
	}
	if filter.LowBattery, ok = optionalBool(ctx, "low_battery"); !ok {
		return FleetTelemetryFilter{}, false
	}
	if filter.Limit, ok = ParseLimit(ctx); !ok {
		return FleetTelemetryFilter{}, false
	}
	return filter, true
}

// ParseFixedDutyFilter reads the FIXED-duty view query: zone_id, ready,
// reason, on_duty, limit and cursor. The reason code and the limit range are
// checked by ListFixedDutyUnits.
func ParseFixedDutyFilter(ctx *gin.Context) (FixedDutyFilter, bool) {
	filter := FixedDutyFilter{Reason: ctx.Query("reason"), Cursor: ctx.Query("cursor")}
	if raw, ok := ctx.GetQuery("zone_id"); ok {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil {
			WriteError(ctx, apiError(http.StatusBadRequest, "invalid_zone_id", "zone_id must be a UUID."))
			return FixedDutyFilter{}, false
		}
		filter.ZoneID = &id
	}
	var ok bool
	if filter.Ready, ok = optionalBool(ctx, "ready"); !ok {
		return FixedDutyFilter{}, false
	}
	if filter.OnDuty, ok = optionalBool(ctx, "on_duty"); !ok {
		return FixedDutyFilter{}, false
	}
	if filter.Limit, ok = ParseLimit(ctx); !ok {
		return FixedDutyFilter{}, false
	}
	return filter, true
}
