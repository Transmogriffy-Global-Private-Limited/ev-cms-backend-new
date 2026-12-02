package driverauth

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const maxRequestBytes int64 = 32 * 1024

type handler struct{ service *Service }

// RegisterRoutes mounts the Driver plane, normally at /api/v1/driver.
func RegisterRoutes(group *gin.RouterGroup, service *Service) {
	h := &handler{service: service}
	group.Use(noStore)

	auth := group.Group("/auth")
	auth.POST("/signup", h.signup)
	auth.POST("/signup/verify", h.verifySignup)
	auth.POST("/signup/resend", h.resendSignup)
	auth.POST("/login", h.login)
	auth.POST("/login/verify", h.verifyLogin)
	auth.POST("/login/resend", h.resendLogin)
	auth.POST("/refresh", h.refresh)
	auth.POST("/password/forgot", h.forgotPassword)
	auth.POST("/password/reset/resend", h.resendPasswordReset)
	auth.POST("/password/reset", h.resetPassword)

	strict := group.Group("")
	strict.Use(service.Authenticate(), RequireAppID())
	strict.GET("/me", h.me)
	strict.GET("/auth/sessions", h.sessions)
	strict.POST("/auth/password/change", h.changePassword)

	// Termination routes stay callable after CoW is disabled (safety exception).
	termination := group.Group("/auth")
	termination.Use(service.AuthenticateTermination(), RequireAppID())
	termination.DELETE("/sessions/:session_id", h.revokeSession)
	termination.POST("/logout", h.logout)
	termination.POST("/logout-all", h.logoutAll)
}

func (h *handler) signup(ctx *gin.Context) {
	var request SignupRequest
	if !decode(ctx, &request) {
		return
	}
	response, err := h.service.Signup(ctx.Request.Context(), ctx.GetHeader(CPOAppIDHeader), request, requestMetadata(ctx))
	respond(ctx, http.StatusAccepted, response, err)
}

func (h *handler) verifySignup(ctx *gin.Context) {
	var request ChallengeRequest
	if !decode(ctx, &request) {
		return
	}
	response, err := h.service.VerifySignup(ctx.Request.Context(), ctx.GetHeader(CPOAppIDHeader), request, requestMetadata(ctx))
	respond(ctx, http.StatusCreated, response, err)
}

func (h *handler) resendSignup(ctx *gin.Context) {
	var request ResendRequest
	if !decode(ctx, &request) {
		return
	}
	response, err := h.service.ResendSignup(ctx.Request.Context(), ctx.GetHeader(CPOAppIDHeader), request, requestMetadata(ctx))
	respond(ctx, http.StatusAccepted, response, err)
}

func (h *handler) login(ctx *gin.Context) {
	var request LoginRequest
	if !decode(ctx, &request) {
		return
	}
	response, err := h.service.Login(ctx.Request.Context(), ctx.GetHeader(CPOAppIDHeader), request, requestMetadata(ctx))
	respond(ctx, http.StatusAccepted, response, err)
}

func (h *handler) verifyLogin(ctx *gin.Context) {
	var request ChallengeRequest
	if !decode(ctx, &request) {
		return
	}
	response, err := h.service.VerifyLogin(ctx.Request.Context(), ctx.GetHeader(CPOAppIDHeader), request, requestMetadata(ctx))
	respond(ctx, http.StatusOK, response, err)
}

func (h *handler) resendLogin(ctx *gin.Context) {
	var request ResendRequest
	if !decode(ctx, &request) {
		return
	}
	response, err := h.service.ResendLogin(ctx.Request.Context(), ctx.GetHeader(CPOAppIDHeader), request, requestMetadata(ctx))
	respond(ctx, http.StatusAccepted, response, err)
}

func (h *handler) refresh(ctx *gin.Context) {
	var request RefreshRequest
	if !decode(ctx, &request) {
		return
	}
	response, err := h.service.Refresh(ctx.Request.Context(), ctx.GetHeader(CPOAppIDHeader), request, requestMetadata(ctx))
	respond(ctx, http.StatusOK, response, err)
}

func (h *handler) forgotPassword(ctx *gin.Context) {
	var request ForgotPasswordRequest
	if !decode(ctx, &request) {
		return
	}
	err := h.service.ForgotPassword(ctx.Request.Context(), ctx.GetHeader(CPOAppIDHeader), request, requestMetadata(ctx))
	respond(ctx, http.StatusAccepted, gin.H{"message": "If the driver account is eligible, a password reset code will be sent."}, err)
}

func (h *handler) resendPasswordReset(ctx *gin.Context) {
	var request ResendRequest
	if !decode(ctx, &request) {
		return
	}
	response, err := h.service.ResendPasswordReset(ctx.Request.Context(), ctx.GetHeader(CPOAppIDHeader), request, requestMetadata(ctx))
	respond(ctx, http.StatusAccepted, response, err)
}

func (h *handler) resetPassword(ctx *gin.Context) {
	var request ResetPasswordRequest
	if !decode(ctx, &request) {
		return
	}
	err := h.service.ResetPassword(ctx.Request.Context(), ctx.GetHeader(CPOAppIDHeader), request, requestMetadata(ctx))
	respond(ctx, http.StatusOK, gin.H{"message": "Password reset. Sign in again."}, err)
}

func (h *handler) me(ctx *gin.Context) {
	principal, ok := CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, errUnauthorized)
		return
	}
	ctx.JSON(http.StatusOK, h.service.Me(principal))
}

func (h *handler) sessions(ctx *gin.Context) {
	principal, ok := CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, errUnauthorized)
		return
	}
	sessions, err := h.service.ListSessions(ctx.Request.Context(), principal)
	respond(ctx, http.StatusOK, gin.H{"sessions": sessions}, err)
}

func (h *handler) changePassword(ctx *gin.Context) {
	principal, ok := CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, errUnauthorized)
		return
	}
	var request ChangePasswordRequest
	if !decode(ctx, &request) {
		return
	}
	err := h.service.ChangePassword(ctx.Request.Context(), principal, request)
	respond(ctx, http.StatusOK, gin.H{"message": "Password changed. All sessions were revoked; sign in again."}, err)
}

func (h *handler) revokeSession(ctx *gin.Context) {
	principal, ok := CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, errUnauthorized)
		return
	}
	sessionID, err := uuid.Parse(ctx.Param("session_id"))
	if err != nil || sessionID == uuid.Nil {
		writeError(ctx, &APIError{http.StatusBadRequest, "invalid_session_id", "The session ID is invalid."})
		return
	}
	if err := h.service.RevokeSession(ctx.Request.Context(), principal, sessionID); err != nil {
		writeError(ctx, err)
		return
	}
	ctx.Status(http.StatusNoContent)
}

func (h *handler) logout(ctx *gin.Context) {
	principal, ok := CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, errUnauthorized)
		return
	}
	if err := h.service.Logout(ctx.Request.Context(), principal); err != nil {
		writeError(ctx, err)
		return
	}
	ctx.Status(http.StatusNoContent)
}

func (h *handler) logoutAll(ctx *gin.Context) {
	principal, ok := CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, errUnauthorized)
		return
	}
	if err := h.service.LogoutAll(ctx.Request.Context(), principal); err != nil {
		writeError(ctx, err)
		return
	}
	ctx.Status(http.StatusNoContent)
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
		writeError(ctx, &APIError{http.StatusBadRequest, "invalid_request", message})
		return false
	}
	return true
}

func requestMetadata(ctx *gin.Context) RequestMetadata {
	address := strings.TrimSpace(ctx.ClientIP())
	var pointer *string
	if address != "" {
		pointer = &address
	}
	return RequestMetadata{IPAddress: pointer, UserAgent: ctx.Request.UserAgent()}
}

func writeError(ctx *gin.Context, err error) {
	if apiError, ok := asAPIError(err); ok {
		cmsmiddleware.LogHandledError(ctx, "driver_auth", apiError.Code, apiError.Status, err)
		ctx.JSON(apiError.Status, gin.H{"error": gin.H{"code": apiError.Code, "message": apiError.Message}})
		return
	}
	cmsmiddleware.LogHandledError(ctx, "driver_auth", "internal_error", http.StatusInternalServerError, err)
	ctx.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "internal_error", "message": "The request could not be completed."}})
}

func noStore(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("Pragma", "no-cache")
	ctx.Next()
}
