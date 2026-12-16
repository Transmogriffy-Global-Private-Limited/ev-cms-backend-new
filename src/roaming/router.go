package roaming

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
)

const maxRequestBytes = 32 << 10

// RegisterCustomerRoutes mounts the customer van booking routes on the
// customer app group (normally /api/v1/app). Every route needs a customer
// session and the matching X-CPO-App-ID header.
func RegisterCustomerRoutes(group *gin.RouterGroup, customers *customerauth.Service, service *Service) {
	roaming := group.Group("/cow/roaming", noStore, customers.Authenticate(), customerauth.RequireAppID())
	roaming.POST("/searches", func(ctx *gin.Context) {
		principal, ok := customerauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		var request SearchRequest
		if err := readBody(ctx, &request); err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.Search(ctx.Request.Context(), principal, request)
		respond(ctx, http.StatusOK, view, err)
	})
}

var errForbidden = apiError(http.StatusForbidden, "forbidden", "This session cannot use van booking.")

func readBody(ctx *gin.Context, target any) error {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, maxRequestBytes)
	body, err := io.ReadAll(ctx.Request.Body)
	if err != nil {
		if strings.Contains(err.Error(), "http: request body too large") {
			return apiError(http.StatusBadRequest, "invalid_request", "The request body is too large.")
		}
		return apiError(http.StatusBadRequest, "invalid_request", "The request body is invalid.")
	}
	if strings.TrimSpace(string(body)) == "" {
		body = []byte("{}")
	}
	if err := decodeStrict(body, target); err != nil {
		return apiError(http.StatusBadRequest, "invalid_request", "The request body is invalid.")
	}
	return nil
}

func respond(ctx *gin.Context, status int, view any, err error) {
	if err != nil {
		writeError(ctx, err)
		return
	}
	ctx.JSON(status, view)
}

func writeError(ctx *gin.Context, err error) {
	var apiErr *customerauth.APIError
	if errors.As(err, &apiErr) {
		cmsmiddleware.LogHandledError(ctx, "cow_roaming", apiErr.Code, apiErr.Status, err)
		ctx.JSON(apiErr.Status, gin.H{"error": gin.H{"code": apiErr.Code, "message": apiErr.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "cow_roaming", "internal_error", http.StatusInternalServerError, err)
	ctx.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "internal_error", "message": "The request could not be completed."}})
}

func noStore(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("Pragma", "no-cache")
	ctx.Next()
}
