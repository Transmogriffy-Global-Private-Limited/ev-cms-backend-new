package driverapplication

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
)

const maxRequestBytes int64 = 32 * 1024

// RegisterDriverRoutes mounts the Driver's own application routes on the
// Driver group (normally /api/v1/driver). Every route requires a strict Driver
// session (ACTIVE CPO, CoW enabled, usable account) and the matching
// X-CPO-App-ID header.
func RegisterDriverRoutes(group *gin.RouterGroup, authService *driverauth.Service, service *Service) {
	routes := group.Group("/application", noStore, authService.Authenticate(), driverauth.RequireAppID())
	routes.GET("", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		view, err := service.GetOwn(ctx.Request.Context(), principal)
		respond(ctx, http.StatusOK, view, err)
	})
	routes.PUT("", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		var request SaveRequest
		if !decode(ctx, &request) {
			return
		}
		view, err := service.SaveOwn(ctx.Request.Context(), principal, request)
		respond(ctx, http.StatusOK, view, err)
	})
	routes.POST("/submit", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		var request VersionRequest
		if !decode(ctx, &request) {
			return
		}
		view, err := service.SubmitOwn(ctx.Request.Context(), principal, request)
		respond(ctx, http.StatusOK, view, err)
	})
	routes.POST("/withdraw", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		var request ReasonRequest
		if !decode(ctx, &request) {
			return
		}
		view, err := service.WithdrawOwn(ctx.Request.Context(), principal, request)
		respond(ctx, http.StatusOK, view, err)
	})
	routes.GET("/history", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		history, err := service.HistoryOwn(ctx.Request.Context(), principal)
		respond(ctx, http.StatusOK, history, err)
	})
	registerDocumentRoutes(routes, service)
}

func respond(ctx *gin.Context, status int, body any, err error) {
	if err != nil {
		writeError(ctx, err)
		return
	}
	ctx.JSON(status, body)
}

func decode(ctx *gin.Context, destination any) bool {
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

// WriteError renders an error from this package in the CMS error envelope.
// CPO route handlers may use it, or their own writer for *auth.APIError.
func WriteError(ctx *gin.Context, err error) { writeError(ctx, err) }

func writeError(ctx *gin.Context, err error) {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		cmsmiddleware.LogHandledError(ctx, "driver_application", apiErr.Code, apiErr.Status, err)
		ctx.JSON(apiErr.Status, gin.H{"error": gin.H{"code": apiErr.Code, "message": apiErr.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "driver_application", "internal_error", http.StatusInternalServerError, err)
	ctx.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "internal_error", "message": "The request could not be completed."}})
}

func noStore(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("Pragma", "no-cache")
	ctx.Next()
}
