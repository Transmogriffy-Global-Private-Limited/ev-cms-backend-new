package webpush

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
)

const maxJSONBodyBytes = 32 << 10

func writeError(ctx *gin.Context, err error) {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		cmsmiddleware.LogHandledError(ctx, "webpush", apiErr.Code, apiErr.Status, err)
		ctx.JSON(apiErr.Status, gin.H{"error": gin.H{"code": apiErr.Code, "message": apiErr.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "webpush", "internal_error", http.StatusInternalServerError, err)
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

type subscribeRequest struct {
	Endpoint       string `json:"endpoint"`
	ExpirationTime any    `json:"expirationTime"`
	Keys           struct {
		P256DH string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

type unsubscribeRequest struct {
	Endpoint *string `json:"endpoint"`
}

// RegisterCPORoutes mounts the 3 CPO browser pop-up routes on group (normally
// /api/v1/cpo), open to any signed-in CPO staff member.
func RegisterCPORoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(cmsmiddleware.NoStore, authService.Authenticate(), auth.RequireCPOAppID())

	group.GET("/browser-popups/key", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		view, err := service.Key(ctx.Request.Context(), principal)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	group.POST("/browser-popups/subscribe", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var req subscribeRequest
		if !decodeJSON(ctx, &req) {
			return
		}
		var sub Subscription
		sub.Endpoint = req.Endpoint
		sub.Keys.P256dh = req.Keys.P256DH
		sub.Keys.Auth = req.Keys.Auth
		if err := service.Subscribe(ctx.Request.Context(), principal, sub); err != nil {
			writeError(ctx, err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})

	group.POST("/browser-popups/unsubscribe", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var req unsubscribeRequest
		if !decodeJSON(ctx, &req) {
			return
		}
		if req.Endpoint == nil {
			writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "endpoint is required."})
			return
		}
		if err := service.Unsubscribe(ctx.Request.Context(), principal, *req.Endpoint); err != nil {
			writeError(ctx, err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})
}
