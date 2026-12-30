package cpomailbox

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
)

const maxJSONBodyBytes = 32 << 10

func writeError(ctx *gin.Context, err error) {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		cmsmiddleware.LogHandledError(ctx, "cpo_mailbox", apiErr.Code, apiErr.Status, err)
		ctx.JSON(apiErr.Status, gin.H{"error": gin.H{"code": apiErr.Code, "message": apiErr.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "cpo_mailbox", "internal_error", http.StatusInternalServerError, err)
	ctx.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "internal_error", "message": "An internal error occurred."}})
}

func decodeJSON(ctx *gin.Context, target any) bool {
	if ctx.Request.Body == nil {
		writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "A JSON request body is required."})
		return false
	}
	decoder := json.NewDecoder(io.LimitReader(ctx.Request.Body, maxJSONBodyBytes+1))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "Invalid JSON request body."})
		return false
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "Request body must contain a single JSON object."})
		return false
	}
	return true
}

func requirePrincipal(ctx *gin.Context) (auth.Principal, bool) {
	principal, ok := auth.CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, &auth.APIError{Status: http.StatusForbidden, Code: "forbidden", Message: "Access denied."})
		return auth.Principal{}, false
	}
	return principal, true
}

// RegisterCPORoutes mounts the 4 CPO mailbox routes on group (normally
// /api/v1/cpo), guarded by settings.read / settings.manage.
func RegisterCPORoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(cmsmiddleware.NoStore, authService.Authenticate(), auth.RequireCPOAppID())

	read := group.Group("", auth.RequireCPOPermission(service.database, cpopermissions.SettingsRead))
	manage := group.Group("", auth.RequireCPOPermission(service.database, cpopermissions.SettingsManage))

	read.GET("/mailbox", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		view, err := service.Get(ctx.Request.Context(), principal)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	manage.PUT("/mailbox", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var req Request
		if !decodeJSON(ctx, &req) {
			return
		}
		view, err := service.Put(ctx.Request.Context(), principal, req)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	manage.POST("/mailbox/test", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		view, err := service.TestAgain(ctx.Request.Context(), principal)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	manage.DELETE("/mailbox", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		if err := service.Delete(ctx.Request.Context(), principal); err != nil {
			writeError(ctx, err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})
}
