package cpoanalytics

import (
	"errors"
	"net/http"
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func writeError(ctx *gin.Context, err error) {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		cmsmiddleware.LogHandledError(ctx, "cpo_analytics", apiErr.Code, apiErr.Status, err)
		ctx.JSON(apiErr.Status, gin.H{"error": gin.H{"code": apiErr.Code, "message": apiErr.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "cpo_analytics", "internal_error", http.StatusInternalServerError, err)
	ctx.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "internal_error", "message": "An internal error occurred."}})
}

func requirePrincipal(ctx *gin.Context) (auth.Principal, bool) {
	principal, ok := auth.CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, apiError(http.StatusForbidden, "forbidden", "You do not have access to this operation."))
		return auth.Principal{}, false
	}
	return principal, true
}

func bindQuery(ctx *gin.Context, target any) bool {
	if err := ctx.ShouldBindQuery(target); err != nil {
		writeError(ctx, apiError(http.StatusBadRequest, "invalid_request", "Invalid query parameter."))
		return false
	}
	return true
}

func optionalUUIDQuery(ctx *gin.Context, name string) (*uuid.UUID, bool) {
	raw := strings.TrimSpace(ctx.Query(name))
	if raw == "" {
		return nil, true
	}
	id, err := uuid.Parse(raw)
	if err != nil || id == uuid.Nil {
		writeError(ctx, apiError(http.StatusBadRequest, "invalid_request", name+" must be a valid UUID."))
		return nil, false
	}
	return &id, true
}

func respond(ctx *gin.Context, body any, err error) {
	if err != nil {
		writeError(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, body)
}

// RegisterCPORoutes mounts the 9 read-only CPO analytics routes on group
// (normally /api/v1/cpo/analytics).
func RegisterCPORoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(cmsmiddleware.NoStore, authService.Authenticate(), auth.RequireCPOAppID())

	read := group.Group("", auth.RequireCPOPermission(service.database, cpopermissions.AnalyticsRead))

	read.GET("/overview", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var query Query
		if !bindQuery(ctx, &query) {
			return
		}
		body, err := service.Overview(ctx.Request.Context(), principal, query)
		respond(ctx, body, err)
	})

	read.GET("/trends", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var query TrendsQuery
		if !bindQuery(ctx, &query) {
			return
		}
		hubID, ok := optionalUUIDQuery(ctx, "hub_id")
		if !ok {
			return
		}
		query.HubID = hubID
		body, err := service.Trends(ctx.Request.Context(), principal, query)
		respond(ctx, body, err)
	})

	read.GET("/chargers", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var query RowsQuery
		if !bindQuery(ctx, &query) {
			return
		}
		hubID, ok := optionalUUIDQuery(ctx, "hub_id")
		if !ok {
			return
		}
		query.HubID = hubID
		body, err := service.Chargers(ctx.Request.Context(), principal, query)
		respond(ctx, body, err)
	})

	read.GET("/hubs", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var query RowsQuery
		if !bindQuery(ctx, &query) {
			return
		}
		hubID, ok := optionalUUIDQuery(ctx, "hub_id")
		if !ok {
			return
		}
		query.HubID = hubID
		body, err := service.Hubs(ctx.Request.Context(), principal, query)
		respond(ctx, body, err)
	})

	read.GET("/busiest-hours", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var query HoursQuery
		if !bindQuery(ctx, &query) {
			return
		}
		hubID, ok := optionalUUIDQuery(ctx, "hub_id")
		if !ok {
			return
		}
		chargerID, ok := optionalUUIDQuery(ctx, "charger_id")
		if !ok {
			return
		}
		query.HubID = hubID
		query.ChargerID = chargerID
		body, err := service.BusiestHours(ctx.Request.Context(), principal, query)
		respond(ctx, body, err)
	})

	read.GET("/uptime", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var query Query
		if !bindQuery(ctx, &query) {
			return
		}
		body, err := service.Uptime(ctx.Request.Context(), principal, query)
		respond(ctx, body, err)
	})

	read.GET("/customers", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var query Query
		if !bindQuery(ctx, &query) {
			return
		}
		body, err := service.Customers(ctx.Request.Context(), principal, query)
		respond(ctx, body, err)
	})

	read.GET("/money", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var query Query
		if !bindQuery(ctx, &query) {
			return
		}
		body, err := service.Money(ctx.Request.Context(), principal, query)
		respond(ctx, body, err)
	})

	read.GET("/vans", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var query Query
		if !bindQuery(ctx, &query) {
			return
		}
		body, err := service.VanService(ctx.Request.Context(), principal, query)
		respond(ctx, body, err)
	})
}

// RegisterReportRoutes mounts the CPO CSV report download route on group
// (normally /api/v1/cpo/reports), guarded by reports.download.
func RegisterReportRoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(cmsmiddleware.NoStore, authService.Authenticate(), auth.RequireCPOAppID())

	download := group.Group("", auth.RequireCPOPermission(service.database, cpopermissions.ReportsDownload))
	download.GET("/:report/download", func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var query Query
		if !bindQuery(ctx, &query) {
			return
		}
		if err := service.ServeDownload(ctx.Writer, ctx.Request, principal, ctx.Param("report"), query); err != nil {
			writeError(ctx, err)
		}
	})
}
