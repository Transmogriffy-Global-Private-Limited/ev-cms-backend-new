package office

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const maxJSONBodyBytes = 32 << 10

func writeError(ctx *gin.Context, err error) {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		cmsmiddleware.LogHandledError(ctx, "office", apiErr.Code, apiErr.Status, err)
		ctx.JSON(apiErr.Status, gin.H{"error": gin.H{"code": apiErr.Code, "message": apiErr.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "office", "internal_error", http.StatusInternalServerError, err)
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

type choiceRequest struct {
	Email *bool `json:"email"`
	Popup *bool `json:"popup"`
}

// RegisterCPORoutes mounts the 5 CPO office bell and notification-choice routes
// on group (normally /api/v1/cpo). Per-topic permissions are checked inside
// the service.
func RegisterCPORoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(cmsmiddleware.NoStore, authService.Authenticate(), auth.RequireCPOAppID())

	group.GET("/office-messages", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var topic *Topic
		if raw := strings.TrimSpace(ctx.Query("topic")); raw != "" {
			t := Topic(raw)
			topic = &t
		}
		var before *time.Time
		if raw := strings.TrimSpace(ctx.Query("before")); raw != "" {
			parsed, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil {
				writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_cursor", Message: "before must be an RFC3339 timestamp."})
				return
			}
			utc := parsed.UTC()
			before = &utc
		}
		var beforeID *uuid.UUID
		if raw := strings.TrimSpace(ctx.Query("before_id")); raw != "" {
			id, err := uuid.Parse(raw)
			if err != nil || id == uuid.Nil {
				writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_cursor", Message: "before_id must be a valid UUID."})
				return
			}
			beforeID = &id
		}
		page, err := service.List(ctx.Request.Context(), principal, topic, before, beforeID)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, page)
	})

	group.POST("/office-messages/:message_id/read", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		id, err := uuid.Parse(ctx.Param("message_id"))
		if err != nil || id == uuid.Nil {
			writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "message_id must be a valid UUID."})
			return
		}
		view, err := service.MarkRead(ctx.Request.Context(), principal, id)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	group.POST("/office-messages/read-all", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		view, err := service.MarkAllRead(ctx.Request.Context(), principal)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	group.GET("/notification-choices", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		view, err := service.Choices(ctx.Request.Context(), principal)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	group.PUT("/notification-choices/:topic", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var req choiceRequest
		if !decodeJSON(ctx, &req) {
			return
		}
		topic := Topic(strings.TrimSpace(ctx.Param("topic")))
		if req.Email == nil || (req.Popup == nil && topic != Topic("daily_summary")) {
			writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "email and popup are required."})
			return
		}
		popup := false
		if req.Popup != nil {
			popup = *req.Popup
		}
		view, err := service.Choose(ctx.Request.Context(), principal, topic, *req.Email, popup)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})
}
