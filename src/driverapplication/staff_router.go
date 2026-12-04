package driverapplication

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func requireStaffPrincipal(ctx *gin.Context) (auth.Principal, bool) {
	principal, ok := auth.CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, errForbidden)
		return auth.Principal{}, false
	}
	return principal, true
}

func applicationIDParam(ctx *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(ctx.Param("application_id"))
	if err != nil || id == uuid.Nil {
		writeError(ctx, errNotFound)
		return uuid.Nil, false
	}
	return id, true
}

func parseListFilter(ctx *gin.Context) (ListFilter, bool) {
	var statuses []string
	for _, raw := range ctx.QueryArray("status") {
		for _, part := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				statuses = append(statuses, trimmed)
			}
		}
	}
	filter := ListFilter{
		Statuses: statuses,
		Query:    ctx.Query("q"),
		Cursor:   ctx.Query("cursor"),
	}
	if raw, ok := ctx.GetQuery("driver_id"); ok {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil {
			writeError(ctx, apiError(http.StatusBadRequest, "invalid_driver_id", "driver_id must be a UUID."))
			return ListFilter{}, false
		}
		filter.DriverID = &id
	}
	if raw, ok := ctx.GetQuery("limit"); ok && raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil {
			writeError(ctx, apiError(http.StatusBadRequest, "invalid_limit", "limit must be an integer."))
			return ListFilter{}, false
		}
		filter.Limit = limit
	}
	return filter, true
}

// RegisterCPORoutes mounts the 9 CPO staff review and document verification
// routes for CoW Driver applications on group (normally
// /api/v1/cpo/cow/driver-applications).
func RegisterCPORoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(
		cmsmiddleware.NoStore,
		authService.Authenticate(),
		auth.RequireCPOAppID(),
	)

	read := group.Group("", cow.RequirePermission(service.database, cpopermissions.CowDriversRead))
	review := group.Group("", cow.RequirePermission(service.database, cpopermissions.CowDriversReview))

	read.GET("", func(ctx *gin.Context) {
		principal, ok := requireStaffPrincipal(ctx)
		if !ok {
			return
		}
		filter, ok := parseListFilter(ctx)
		if !ok {
			return
		}
		page, err := service.ListApplications(ctx.Request.Context(), principal, filter)
		respond(ctx, http.StatusOK, page, err)
	})

	read.GET("/:application_id", func(ctx *gin.Context) {
		principal, ok := requireStaffPrincipal(ctx)
		if !ok {
			return
		}
		id, ok := applicationIDParam(ctx)
		if !ok {
			return
		}
		detail, err := service.GetApplication(ctx.Request.Context(), principal, id)
		respond(ctx, http.StatusOK, detail, err)
	})

	review.POST("/:application_id/start-review", func(ctx *gin.Context) {
		principal, ok := requireStaffPrincipal(ctx)
		if !ok {
			return
		}
		id, ok := applicationIDParam(ctx)
		if !ok {
			return
		}
		var req ReasonRequest
		if !decode(ctx, &req) {
			return
		}
		view, err := service.StartReview(ctx.Request.Context(), principal, id, req)
		respond(ctx, http.StatusOK, view, err)
	})

	review.POST("/:application_id/request-changes", func(ctx *gin.Context) {
		principal, ok := requireStaffPrincipal(ctx)
		if !ok {
			return
		}
		id, ok := applicationIDParam(ctx)
		if !ok {
			return
		}
		var req ReasonRequest
		if !decode(ctx, &req) {
			return
		}
		view, err := service.RequestChanges(ctx.Request.Context(), principal, id, req)
		respond(ctx, http.StatusOK, view, err)
	})

	review.POST("/:application_id/approve", func(ctx *gin.Context) {
		principal, ok := requireStaffPrincipal(ctx)
		if !ok {
			return
		}
		id, ok := applicationIDParam(ctx)
		if !ok {
			return
		}
		var req ReasonRequest
		if !decode(ctx, &req) {
			return
		}
		view, err := service.Approve(ctx.Request.Context(), principal, id, req)
		respond(ctx, http.StatusOK, view, err)
	})

	review.POST("/:application_id/reject", func(ctx *gin.Context) {
		principal, ok := requireStaffPrincipal(ctx)
		if !ok {
			return
		}
		id, ok := applicationIDParam(ctx)
		if !ok {
			return
		}
		var req ReasonRequest
		if !decode(ctx, &req) {
			return
		}
		view, err := service.Reject(ctx.Request.Context(), principal, id, req)
		respond(ctx, http.StatusOK, view, err)
	})

	read.GET("/:application_id/documents/:doc_type/files/:side", func(ctx *gin.Context) {
		principal, ok := requireStaffPrincipal(ctx)
		if !ok {
			return
		}
		id, ok := applicationIDParam(ctx)
		if !ok {
			return
		}
		file, err := service.DocumentFile(ctx.Request.Context(), principal, id, ctx.Param("doc_type"), ctx.Param("side"))
		if err != nil {
			writeError(ctx, err)
			return
		}
		WriteDocumentFile(ctx, file)
	})

	review.POST("/:application_id/documents/:doc_type/verify", func(ctx *gin.Context) {
		principal, ok := requireStaffPrincipal(ctx)
		if !ok {
			return
		}
		id, ok := applicationIDParam(ctx)
		if !ok {
			return
		}
		var req DocumentReviewRequest
		if !decode(ctx, &req) {
			return
		}
		res, err := service.VerifyDocument(ctx.Request.Context(), principal, id, ctx.Param("doc_type"), req)
		respond(ctx, http.StatusOK, res, err)
	})

	review.POST("/:application_id/documents/:doc_type/reject", func(ctx *gin.Context) {
		principal, ok := requireStaffPrincipal(ctx)
		if !ok {
			return
		}
		id, ok := applicationIDParam(ctx)
		if !ok {
			return
		}
		var req DocumentReviewRequest
		if !decode(ctx, &req) {
			return
		}
		res, err := service.RejectDocument(ctx.Request.Context(), principal, id, ctx.Param("doc_type"), req)
		respond(ctx, http.StatusOK, res, err)
	})
}
