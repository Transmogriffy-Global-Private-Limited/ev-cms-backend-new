package inbox

import (
	"errors"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

var errUnauthorized = &customerauth.APIError{Status: http.StatusUnauthorized, Code: "unauthorized", Message: "Authentication is required."}

// RegisterCustomerRoutes mounts the inbox on the customer group (normally
// /api/v1/app). Every route needs the customer Bearer and X-CPO-App-ID.
func RegisterCustomerRoutes(group *gin.RouterGroup, customers *customerauth.Service, service *Service) {
	mount(group.Group("/inbox", cmsmiddleware.NoStore, customers.Authenticate(), customerauth.RequireAppID()), service, func(ctx *gin.Context) (box, bool) {
		principal, ok := customerauth.CurrentPrincipal(ctx)
		return customerBox(principal.CPOID, principal.CustomerID), ok
	})
}

// RegisterDriverRoutes mounts the same three routes on the Driver group
// (normally /api/v1/driver), with the Driver Bearer and X-CPO-App-ID.
func RegisterDriverRoutes(group *gin.RouterGroup, drivers *driverauth.Service, service *Service) {
	mount(group.Group("/inbox", cmsmiddleware.NoStore, drivers.Authenticate(), driverauth.RequireAppID()), service, func(ctx *gin.Context) (box, bool) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		return driverBox(principal.CPOID, principal.DriverID), ok
	})
}

func mount(inbox *gin.RouterGroup, service *Service, own func(*gin.Context) (box, bool)) {
	inbox.GET("", func(ctx *gin.Context) {
		of, ok := own(ctx)
		if !ok {
			writeError(ctx, errUnauthorized)
			return
		}
		query, err := pageQuery(ctx)
		if err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.list(ctx.Request.Context(), of, query)
		respond(ctx, view, err)
	})
	inbox.POST("/read-all", func(ctx *gin.Context) {
		of, ok := own(ctx)
		if !ok {
			writeError(ctx, errUnauthorized)
			return
		}
		view, err := service.markAllRead(ctx.Request.Context(), of)
		respond(ctx, view, err)
	})
	inbox.POST("/:message_id/read", func(ctx *gin.Context) {
		of, ok := own(ctx)
		if !ok {
			writeError(ctx, errUnauthorized)
			return
		}
		id, err := uuid.Parse(ctx.Param("message_id"))
		if err != nil {
			writeError(ctx, errNotFound)
			return
		}
		view, err := service.markRead(ctx.Request.Context(), of, id)
		respond(ctx, view, err)
	})
}

func pageQuery(ctx *gin.Context) (Query, error) {
	query := Query{}
	if raw := ctx.Query("before"); raw != "" {
		at, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return query, errCursor
		}
		query.Before = &at
	}
	if raw := ctx.Query("before_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			return query, errCursor
		}
		query.BeforeID = &id
	}
	return query, nil
}

func respond(ctx *gin.Context, view any, err error) {
	if err != nil {
		writeError(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, view)
}

func writeError(ctx *gin.Context, err error) {
	var apiErr *customerauth.APIError
	if errors.As(err, &apiErr) {
		cmsmiddleware.LogHandledError(ctx, "inbox", apiErr.Code, apiErr.Status, err)
		ctx.JSON(apiErr.Status, gin.H{"error": gin.H{"code": apiErr.Code, "message": apiErr.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "inbox", "internal_error", http.StatusInternalServerError, err)
	ctx.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "internal_error", "message": "The request could not be completed."}})
}
