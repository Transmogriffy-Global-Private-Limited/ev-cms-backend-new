package broadcast

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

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
		cmsmiddleware.LogHandledError(ctx, "broadcast", apiErr.Code, apiErr.Status, err)
		ctx.JSON(apiErr.Status, gin.H{"error": gin.H{"code": apiErr.Code, "message": apiErr.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "broadcast", "internal_error", http.StatusInternalServerError, err)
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

func newsIDParam(ctx *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(ctx.Param("news_id"))
	if err != nil || id == uuid.Nil {
		writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "news_id must be a valid UUID."})
		return uuid.Nil, false
	}
	return id, true
}

type countRequest struct {
	AllCustomers *bool       `json:"all_customers"`
	GroupIDs     []uuid.UUID `json:"group_ids"`
}

// RegisterCPORoutes mounts the 6 CPO customer-news routes on group (normally
// /api/v1/cpo), guarded by customer_news.send.
func RegisterCPORoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(cmsmiddleware.NoStore, authService.Authenticate(), auth.RequireCPOAppID())

	send := group.Group("", auth.RequireCPOPermission(service.database, cpopermissions.CustomerNewsSend))

	send.GET("/customer-news", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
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
		page, err := service.List(ctx.Request.Context(), principal, before, beforeID)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, page)
	})

	send.POST("/customer-news", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var req Request
		if !decodeJSON(ctx, &req) {
			return
		}
		view, err := service.Create(ctx.Request.Context(), principal, req)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusCreated, view)
	})

	send.POST("/customer-news/count", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var req countRequest
		if !decodeJSON(ctx, &req) {
			return
		}
		if req.AllCustomers == nil {
			writeError(ctx, &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "all_customers is required."})
			return
		}
		view, err := service.Count(ctx.Request.Context(), principal, *req.AllCustomers, req.GroupIDs)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	send.GET("/customer-news/:news_id", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		id, ok := newsIDParam(ctx)
		if !ok {
			return
		}
		view, err := service.Get(ctx.Request.Context(), principal, id)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	send.PUT("/customer-news/:news_id", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		id, ok := newsIDParam(ctx)
		if !ok {
			return
		}
		var req Request
		if !decodeJSON(ctx, &req) {
			return
		}
		view, err := service.Update(ctx.Request.Context(), principal, id, req)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	send.POST("/customer-news/:news_id/cancel", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		id, ok := newsIDParam(ctx)
		if !ok {
			return
		}
		view, err := service.Cancel(ctx.Request.Context(), principal, id)
		if err != nil {
			writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})
}
