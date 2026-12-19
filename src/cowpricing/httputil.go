package cowpricing

// Helpers for the CPO staff route handlers (written by the CPO API team).
// This file mounts no routes.

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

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
		cmsmiddleware.LogHandledError(ctx, "cow_pricing", apiErr.Code, apiErr.Status, err)
		ctx.JSON(apiErr.Status, gin.H{"error": gin.H{"code": apiErr.Code, "message": apiErr.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "cow_pricing", "internal_error", http.StatusInternalServerError, err)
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

// ZoneIDParam, SheetIDParam and PolicyIDParam read the :zone_id, :sheet_id
// and :policy_id path parameters. A value that is not a UUID answers the
// same 404 as a record of another CPO.
func ZoneIDParam(ctx *gin.Context) (uuid.UUID, bool) { return idParam(ctx, "zone_id", errZoneNotFound) }

func SheetIDParam(ctx *gin.Context) (uuid.UUID, bool) {
	return idParam(ctx, "sheet_id", errSheetNotFound)
}

func PolicyIDParam(ctx *gin.Context) (uuid.UUID, bool) {
	return idParam(ctx, "policy_id", errPolicyNotFound)
}

func SettingsIDParam(ctx *gin.Context) (uuid.UUID, bool) {
	return idParam(ctx, "settings_id", errSettingsNotFound)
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

// ParsePriceSheetFilter reads the optional channel and status query
// parameters for ListZonePriceSheets (values are checked by the service).
func ParsePriceSheetFilter(ctx *gin.Context) PriceSheetFilter {
	return PriceSheetFilter{Channel: ctx.Query("channel"), Status: ctx.Query("status")}
}
