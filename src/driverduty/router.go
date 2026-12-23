package driverduty

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const maxRequestBytes = 32 << 10

// RegisterDriverRoutes mounts the Driver's own work, duty, daily summary and
// document routes on the
// Driver group (normally /api/v1/driver). Every route requires a strict Driver
// session and the matching X-CPO-App-ID header. Start and end take no body.
func RegisterDriverRoutes(group *gin.RouterGroup, authService *driverauth.Service, service *Service) {
	guard := []gin.HandlerFunc{noStore, authService.Authenticate(), driverauth.RequireAppID()}
	work := group.Group("/work", guard...)
	work.GET("", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		view, err := service.GetOwnWork(ctx.Request.Context(), principal)
		respond(ctx, view, err)
	})
	work.GET("/summary", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		view, err := service.GetOwnSummary(ctx.Request.Context(), principal, ctx.Query("from"), ctx.Query("to"))
		respond(ctx, view, err)
	})
	documents := group.Group("/documents", guard...)
	documents.GET("", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		view, err := service.ListOwnDocuments(ctx.Request.Context(), principal)
		respond(ctx, view, err)
	})
	documents.GET("/:document_id/files/:side", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		documentID, ok := documentIDParam(ctx)
		if !ok {
			return
		}
		file, err := service.OwnDocumentFile(ctx.Request.Context(), principal, documentID, ctx.Param("side"))
		if err != nil {
			writeError(ctx, err)
			return
		}
		writeDocumentFile(ctx, file)
	})
	duty := group.Group("/duty", guard...)
	duty.POST("/start", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		view, err := service.StartOwnDuty(ctx.Request.Context(), principal)
		respond(ctx, view, err)
	})
	duty.POST("/end", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		view, err := service.EndOwnDuty(ctx.Request.Context(), principal)
		respond(ctx, view, err)
	})
	duty.GET("/history", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		limit, ok := ParseLimit(ctx)
		if !ok {
			return
		}
		page, err := service.ListOwnDuty(ctx.Request.Context(), principal, limit, ctx.Query("cursor"))
		respond(ctx, page, err)
	})
}

// ParseLimit reads the optional limit query parameter. It writes 400
// invalid_limit and returns false when it is not an integer. CPO route
// handlers may reuse it.
func ParseLimit(ctx *gin.Context) (int, bool) {
	raw := ctx.Query("limit")
	if raw == "" {
		return 0, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		writeError(ctx, errLimit)
		return 0, false
	}
	return value, true
}

// DecodeJSON reads exactly one JSON object (at most 32 KiB, no unknown fields)
// into destination. It writes 400 invalid_request and returns false otherwise.
// CPO route handlers use it for StaffActionRequest and PolicyRequest.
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
		writeError(ctx, apiError(http.StatusBadRequest, "invalid_request", message))
		return false
	}
	return true
}

// DriverIDParam reads the :driver_id path parameter. A value that is not a
// UUID answers 404 driver_not_found, the same as another CPO's Driver.
func DriverIDParam(ctx *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(ctx.Param("driver_id"))
	if err != nil || id == uuid.Nil {
		writeError(ctx, errDriverNotFound)
		return uuid.Nil, false
	}
	return id, true
}

// ParseRosterFilter reads the staff roster query: status (repeatable or
// comma-separated), on_duty (true or false), q, limit and cursor. It writes
// 400 invalid_on_duty or invalid_limit and returns false on a bad value;
// ListRoster checks the status values and q itself.
func ParseRosterFilter(ctx *gin.Context) (RosterFilter, bool) {
	filter := RosterFilter{Query: ctx.Query("q"), Cursor: ctx.Query("cursor")}
	for _, raw := range ctx.QueryArray("status") {
		for _, status := range strings.Split(raw, ",") {
			if status = strings.TrimSpace(status); status != "" {
				filter.Statuses = append(filter.Statuses, status)
			}
		}
	}
	if raw, ok := ctx.GetQuery("on_duty"); ok {
		value, err := strconv.ParseBool(raw)
		if err != nil || (raw != "true" && raw != "false") {
			writeError(ctx, apiError(http.StatusBadRequest, "invalid_on_duty", "on_duty must be true or false."))
			return RosterFilter{}, false
		}
		filter.OnDuty = &value
	}
	limit, ok := ParseLimit(ctx)
	if !ok {
		return RosterFilter{}, false
	}
	filter.Limit = limit
	return filter, true
}

func respond(ctx *gin.Context, body any, err error) {
	if err != nil {
		writeError(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, body)
}

// WriteError renders an error from this package in the CMS error envelope.
func WriteError(ctx *gin.Context, err error) { writeError(ctx, err) }

func writeError(ctx *gin.Context, err error) {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		cmsmiddleware.LogHandledError(ctx, "driver_duty", apiErr.Code, apiErr.Status, err)
		ctx.JSON(apiErr.Status, gin.H{"error": gin.H{"code": apiErr.Code, "message": apiErr.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "driver_duty", "internal_error", http.StatusInternalServerError, err)
	ctx.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "internal_error", "message": "The request could not be completed."}})
}

func noStore(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("Pragma", "no-cache")
	ctx.Next()
}
