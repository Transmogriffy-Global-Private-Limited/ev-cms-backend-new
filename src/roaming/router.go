package roaming

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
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
	roaming.POST("/bookings", func(ctx *gin.Context) {
		principal, ok := customerauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		var request BookingRequest
		if err := readBody(ctx, &request); err != nil {
			writeError(ctx, err)
			return
		}
		view, created, err := service.CreateBooking(ctx.Request.Context(), principal, ctx.GetHeader("Idempotency-Key"), request)
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		respond(ctx, status, view, err)
	})
	roaming.GET("/bookings", func(ctx *gin.Context) {
		principal, ok := customerauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		query, err := historyQuery(ctx)
		if err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.ListBookings(ctx.Request.Context(), principal, query)
		respond(ctx, http.StatusOK, view, err)
	})
	sendPDF := func(ctx *gin.Context, file InvoiceFile, err error) {
		if err != nil {
			writeError(ctx, err)
			return
		}
		defer file.Content.Close()
		ctx.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.Name}))
		ctx.Header("Content-Type", "application/pdf")
		ctx.Header("X-Content-Type-Options", "nosniff")
		http.ServeContent(ctx.Writer, ctx.Request, file.Name, file.ModTime, file.Content)
	}
	roaming.GET("/bookings/:booking_id/invoice", func(ctx *gin.Context) {
		principal, bookingID, ok := customerBooking(ctx)
		if !ok {
			return
		}
		file, err := service.OpenInvoice(ctx.Request.Context(), principal, bookingID)
		sendPDF(ctx, file, err)
	})
	roaming.GET("/bookings/:booking_id/debit-notes/:debit_note_id", func(ctx *gin.Context) {
		principal, bookingID, ok := customerBooking(ctx)
		if !ok {
			return
		}
		noteID, err := uuid.Parse(ctx.Param("debit_note_id"))
		if err != nil {
			writeError(ctx, errDebitNoteNone)
			return
		}
		file, err := service.OpenDebitNote(ctx.Request.Context(), principal, bookingID, noteID)
		sendPDF(ctx, file, err)
	})
	roaming.GET("/bookings/:booking_id/credit-notes/:credit_note_id", func(ctx *gin.Context) {
		principal, bookingID, ok := customerBooking(ctx)
		if !ok {
			return
		}
		noteID, err := uuid.Parse(ctx.Param("credit_note_id"))
		if err != nil {
			writeError(ctx, errCreditNoteNone)
			return
		}
		file, err := service.OpenCreditNote(ctx.Request.Context(), principal, bookingID, noteID)
		sendPDF(ctx, file, err)
	})
	roaming.GET("/bookings/current", func(ctx *gin.Context) {
		principal, ok := customerauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		view, err := service.GetCurrentBooking(ctx.Request.Context(), principal)
		respond(ctx, http.StatusOK, view, err)
	})
	roaming.GET("/bookings/:booking_id", func(ctx *gin.Context) {
		principal, bookingID, ok := customerBooking(ctx)
		if !ok {
			return
		}
		view, err := service.GetBooking(ctx.Request.Context(), principal, bookingID)
		respond(ctx, http.StatusOK, view, err)
	})
	roaming.POST("/bookings/:booking_id/picks", func(ctx *gin.Context) {
		principal, bookingID, ok := customerBooking(ctx)
		if !ok {
			return
		}
		var request PickRequest
		if err := readBody(ctx, &request); err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.PickAgain(ctx.Request.Context(), principal, bookingID, ctx.GetHeader("Idempotency-Key"), request)
		respond(ctx, http.StatusOK, view, err)
	})
	roaming.POST("/bookings/:booking_id/cancel", func(ctx *gin.Context) {
		principal, bookingID, ok := customerBooking(ctx)
		if !ok {
			return
		}
		var request CancelRequest
		if err := readBody(ctx, &request); err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.CancelBooking(ctx.Request.Context(), principal, bookingID, request)
		respond(ctx, http.StatusOK, view, err)
	})
}

// RegisterDriverRoutes mounts the Driver van booking routes on the Driver
// group (normally /api/v1/driver). Every route needs a strict Driver session
// and the matching X-CPO-App-ID header.
func RegisterDriverRoutes(group *gin.RouterGroup, drivers *driverauth.Service, service *Service) {
	roaming := group.Group("/roaming", noStore, drivers.Authenticate(), driverauth.RequireAppID())
	roaming.GET("/current", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		view, err := service.GetDriverCurrent(ctx.Request.Context(), principal)
		respond(ctx, http.StatusOK, view, err)
	})
	roaming.GET("/jobs", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		query, err := historyQuery(ctx)
		if err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.ListDriverJobs(ctx.Request.Context(), principal, query)
		respond(ctx, http.StatusOK, view, err)
	})
	roaming.POST("/offers/:offer_id/accept", func(ctx *gin.Context) {
		principal, offerID, ok := driverTarget(ctx, "offer_id", errOfferNotFound)
		if !ok {
			return
		}
		if err := readBody(ctx, &struct{}{}); err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.AcceptOffer(ctx.Request.Context(), principal, offerID)
		respond(ctx, http.StatusOK, view, err)
	})
	roaming.POST("/offers/:offer_id/decline", func(ctx *gin.Context) {
		principal, offerID, ok := driverTarget(ctx, "offer_id", errOfferNotFound)
		if !ok {
			return
		}
		var request DeclineRequest
		if err := readBody(ctx, &request); err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.DeclineOffer(ctx.Request.Context(), principal, offerID, request)
		respond(ctx, http.StatusOK, view, err)
	})
	trip := func(path string, step func(context.Context, driverauth.Principal, uuid.UUID, TripRequest) (DriverCurrentView, error)) {
		roaming.POST("/bookings/:booking_id/"+path, func(ctx *gin.Context) {
			principal, bookingID, ok := driverTarget(ctx, "booking_id", errJobNotFound)
			if !ok {
				return
			}
			var request TripRequest
			if err := readBody(ctx, &request); err != nil {
				writeError(ctx, err)
				return
			}
			view, err := step(ctx.Request.Context(), principal, bookingID, request)
			respond(ctx, http.StatusOK, view, err)
		})
	}
	trip("set-off", service.SetOff)
	trip("arrived", service.Arrived)
	trip("no-show", service.NoShow)
	roaming.POST("/bookings/:booking_id/cannot-charge", func(ctx *gin.Context) {
		principal, bookingID, ok := driverTarget(ctx, "booking_id", errJobNotFound)
		if !ok {
			return
		}
		var request CannotChargeRequest
		if err := readBody(ctx, &request); err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.CannotCharge(ctx.Request.Context(), principal, bookingID, request)
		respond(ctx, http.StatusOK, view, err)
	})
	// Charging under the booking (3b Stop B).
	roaming.POST("/bookings/:booking_id/start", func(ctx *gin.Context) {
		principal, bookingID, ok := driverTarget(ctx, "booking_id", errJobNotFound)
		if !ok {
			return
		}
		var request StartRequest
		if err := readBody(ctx, &request); err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.StartCharge(ctx.Request.Context(), principal, bookingID, request, correlationID(ctx))
		respond(ctx, http.StatusOK, view, err)
	})
	roaming.POST("/bookings/:booking_id/stop", func(ctx *gin.Context) {
		principal, bookingID, ok := driverTarget(ctx, "booking_id", errJobNotFound)
		if !ok {
			return
		}
		var request StopRequest
		if err := readBody(ctx, &request); err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.StopCharge(ctx.Request.Context(), principal, bookingID, request, correlationID(ctx))
		respond(ctx, http.StatusOK, view, err)
	})
	roaming.POST("/bookings/:booking_id/finish", func(ctx *gin.Context) {
		principal, bookingID, ok := driverTarget(ctx, "booking_id", errJobNotFound)
		if !ok {
			return
		}
		var request FinishRequest
		if err := readBody(ctx, &request); err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.FinishCharging(ctx.Request.Context(), principal, bookingID, request)
		respond(ctx, http.StatusOK, view, err)
	})
	trip("cable-stowed", service.CableStowed)
	roaming.POST("/bookings/:booking_id/release", func(ctx *gin.Context) {
		principal, bookingID, ok := driverTarget(ctx, "booking_id", errJobNotFound)
		if !ok {
			return
		}
		if err := readBody(ctx, &struct{}{}); err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.ReleaseBooking(ctx.Request.Context(), principal, bookingID)
		respond(ctx, http.StatusOK, view, err)
	})
}

func customerBooking(ctx *gin.Context) (customerauth.Principal, uuid.UUID, bool) {
	principal, ok := customerauth.CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, errForbidden)
		return principal, uuid.Nil, false
	}
	id, err := uuid.Parse(ctx.Param("booking_id"))
	if err != nil {
		writeError(ctx, errBookingNotFound)
		return principal, uuid.Nil, false
	}
	return principal, id, true
}

func driverTarget(ctx *gin.Context, param string, notFound error) (driverauth.Principal, uuid.UUID, bool) {
	principal, ok := driverauth.CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, errForbidden)
		return principal, uuid.Nil, false
	}
	id, err := uuid.Parse(ctx.Param(param))
	if err != nil {
		writeError(ctx, notFound)
		return principal, uuid.Nil, false
	}
	return principal, id, true
}

// correlationID is the CMS request id (the HAL call's correlation), never a
// client header.
func correlationID(ctx *gin.Context) string {
	if requestID, ok := cmsmiddleware.RequestID(ctx); ok && strings.TrimSpace(requestID) != "" {
		return requestID
	}
	return uuid.NewString()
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

// historyQuery reads before and before_id (the next page of a history).
func historyQuery(ctx *gin.Context) (HistoryQuery, error) {
	query := HistoryQuery{}
	if raw := ctx.Query("before"); raw != "" {
		at, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return query, errHistoryCursor
		}
		query.Before = &at
	}
	if raw := ctx.Query("before_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			return query, errHistoryCursor
		}
		query.BeforeID = &id
	}
	return query, nil
}
