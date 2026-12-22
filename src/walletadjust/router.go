package walletadjust

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const maxJSONBodyBytes = 32 << 10

func writeError(ctx *gin.Context, err error) {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		cmsmiddleware.LogHandledError(ctx, "wallet_adjust", apiErr.Code, apiErr.Status, err)
		ctx.JSON(apiErr.Status, gin.H{"error": gin.H{"code": apiErr.Code, "message": apiErr.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "wallet_adjust", "internal_error", http.StatusInternalServerError, err)
	ctx.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "internal_error", "message": "An internal error occurred."}})
}

func decodeJSON(ctx *gin.Context, target any) bool {
	if ctx.Request.Body == nil {
		writeError(ctx, apiError(http.StatusBadRequest, "invalid_request", "A JSON request body is required."))
		return false
	}
	decoder := json.NewDecoder(io.LimitReader(ctx.Request.Body, maxJSONBodyBytes+1))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeError(ctx, apiError(http.StatusBadRequest, "invalid_request", "Invalid JSON request body."))
		return false
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeError(ctx, apiError(http.StatusBadRequest, "invalid_request", "Request body must contain a single JSON object."))
		return false
	}
	return true
}

func customerIDParam(ctx *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(ctx.Param("customer_id"))
	if err != nil || id == uuid.Nil {
		writeError(ctx, apiError(http.StatusBadRequest, "invalid_request", "customer_id must be a valid UUID."))
		return uuid.Nil, false
	}
	return id, true
}

// RegisterCPORoutes mounts the CPO staff wallet adjustment route on group
// (normally /api/v1/cpo).
func RegisterCPORoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(cmsmiddleware.NoStore, authService.Authenticate(), auth.RequireCPOAppID())

	adjust := group.Group("", auth.RequireCPOPermission(service.database, cpopermissions.WalletsAdjust))
	adjust.POST("/customers/:customer_id/wallet-adjustments", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		customerID, ok := customerIDParam(ctx)
		if !ok {
			return
		}
		var req Request
		if !decodeJSON(ctx, &req) {
			return
		}
		result, err := service.Adjust(
			ctx.Request.Context(),
			principal,
			customerID,
			req,
			ctx.GetHeader(IdempotencyKeyHeader),
		)
		if err != nil {
			writeError(ctx, err)
			return
		}
		status := http.StatusCreated
		if result.Replayed {
			status = http.StatusOK
		}
		ctx.JSON(status, result)
	})
}
