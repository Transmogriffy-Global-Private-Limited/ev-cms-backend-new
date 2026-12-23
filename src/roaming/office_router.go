package roaming

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func requireOfficePrincipal(ctx *gin.Context) (auth.Principal, bool) {
	principal, ok := auth.CurrentPrincipal(ctx)
	if !ok {
		cowpricing.WriteError(ctx, officeAPIError(http.StatusForbidden, "forbidden", "Access denied."))
		return auth.Principal{}, false
	}
	return principal, true
}

func officeBookingIDParam(ctx *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(ctx.Param("booking_id"))
	if err != nil || id == uuid.Nil {
		cowpricing.WriteError(ctx, officeAPIError(http.StatusBadRequest, "invalid_request", "booking_id must be a valid UUID."))
		return uuid.Nil, false
	}
	return id, true
}

func officeOptionalUUID(ctx *gin.Context, name string) (*uuid.UUID, bool) {
	raw := strings.TrimSpace(ctx.Query(name))
	if raw == "" {
		return nil, true
	}
	id, err := uuid.Parse(raw)
	if err != nil || id == uuid.Nil {
		cowpricing.WriteError(ctx, errOfficeQuery(name+" must be a valid UUID."))
		return nil, false
	}
	return &id, true
}

func officeOptionalTime(ctx *gin.Context, name string) (*time.Time, bool) {
	raw := strings.TrimSpace(ctx.Query(name))
	if raw == "" {
		return nil, true
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		cowpricing.WriteError(ctx, errOfficeQuery(name+" must be an RFC3339 timestamp."))
		return nil, false
	}
	utc := parsed.UTC()
	return &utc, true
}

func officeOptionalLimit(ctx *gin.Context) (int, bool) {
	raw := strings.TrimSpace(ctx.Query("limit"))
	if raw == "" {
		return 0, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil {
		cowpricing.WriteError(ctx, errOfficeQuery("limit must be an integer."))
		return 0, false
	}
	return limit, true
}

func respondOffice(ctx *gin.Context, body any, err error) {
	if err != nil {
		cowpricing.WriteError(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, body)
}

// RegisterCPORoutes mounts the 8 CPO staff CoW ROAMING booking office routes
// on group (normally /api/v1/cpo/cow/roaming).
func RegisterCPORoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(cmsmiddleware.NoStore, authService.Authenticate(), auth.RequireCPOAppID())

	perm := func(p string) gin.HandlerFunc { return cow.RequirePermission(service.database, p) }

	jobsRead := group.Group("", perm(cpopermissions.CowJobsRead))
	dispatchOverride := group.Group("", perm(cpopermissions.CowDispatchOverride))
	jobsReassign := group.Group("", perm(cpopermissions.CowJobsReassign))
	jobsCancel := group.Group("", perm(cpopermissions.CowJobsCancel))

	jobsRead.GET("/bookings", func(ctx *gin.Context) {
		principal, ok := requireOfficePrincipal(ctx)
		if !ok {
			return
		}
		zoneID, ok := officeOptionalUUID(ctx, "zone_id")
		if !ok {
			return
		}
		driverID, ok := officeOptionalUUID(ctx, "driver_id")
		if !ok {
			return
		}
		customerID, ok := officeOptionalUUID(ctx, "customer_id")
		if !ok {
			return
		}
		from, ok := officeOptionalTime(ctx, "from")
		if !ok {
			return
		}
		to, ok := officeOptionalTime(ctx, "to")
		if !ok {
			return
		}
		before, ok := officeOptionalTime(ctx, "before")
		if !ok {
			return
		}
		beforeID, ok := officeOptionalUUID(ctx, "before_id")
		if !ok {
			return
		}
		limit, ok := officeOptionalLimit(ctx)
		if !ok {
			return
		}
		page, err := service.OfficeBoard(ctx.Request.Context(), principal, OfficeBoardQuery{
			ZoneID:     zoneID,
			Status:     ctx.Query("status"),
			From:       from,
			To:         to,
			DriverID:   driverID,
			CustomerID: customerID,
			Before:     before,
			BeforeID:   beforeID,
			Limit:      limit,
		})
		respondOffice(ctx, page, err)
	})

	jobsRead.GET("/bookings/:booking_id", func(ctx *gin.Context) {
		principal, ok := requireOfficePrincipal(ctx)
		if !ok {
			return
		}
		bookingID, ok := officeBookingIDParam(ctx)
		if !ok {
			return
		}
		detail, err := service.OfficeBooking(ctx.Request.Context(), principal, bookingID)
		respondOffice(ctx, detail, err)
	})

	jobsRead.GET("/bookings/:booking_id/debit-notes/:debit_note_id", func(ctx *gin.Context) {
		downloadOfficeNote(ctx, "debit_note_id", "invalid_debit_note_id", "The debit note ID is invalid.",
			"debit_note_not_found", "The debit note was not found.",
			"debit_note_pending", "The debit note is still being prepared. Try again in a minute.",
			"debit_note_unavailable", "The debit note file is not available. Contact platform support.",
			service.invoices, func(c context.Context, cpoID uuid.UUID, custID *uuid.UUID, ownerID, noteID uuid.UUID) (io.ReadSeekCloser, string, time.Time, error) {
				return service.invoices.OpenDebitNote(c, cpoID, custID, ownerID, noteID)
			},
		)
	})

	jobsRead.GET("/bookings/:booking_id/credit-notes/:credit_note_id", func(ctx *gin.Context) {
		downloadOfficeNote(ctx, "credit_note_id", "invalid_credit_note_id", "The credit note ID is invalid.",
			"credit_note_not_found", "The credit note was not found.",
			"credit_note_pending", "The credit note is still being prepared. Try again in a minute.",
			"credit_note_unavailable", "The credit note file is not available. Contact platform support.",
			service.invoices, func(c context.Context, cpoID uuid.UUID, custID *uuid.UUID, ownerID, noteID uuid.UUID) (io.ReadSeekCloser, string, time.Time, error) {
				return service.invoices.OpenCreditNote(c, cpoID, custID, ownerID, noteID)
			},
		)
	})

	jobsRead.GET("/bookings/:booking_id/van-choices", func(ctx *gin.Context) {
		principal, ok := requireOfficePrincipal(ctx)
		if !ok {
			return
		}
		bookingID, ok := officeBookingIDParam(ctx)
		if !ok {
			return
		}
		choices, err := service.OfficeVanChoices(ctx.Request.Context(), principal, bookingID)
		respondOffice(ctx, choices, err)
	})

	dispatchOverride.POST("/bookings/:booking_id/assign", func(ctx *gin.Context) {
		principal, ok := requireOfficePrincipal(ctx)
		if !ok {
			return
		}
		bookingID, ok := officeBookingIDParam(ctx)
		if !ok {
			return
		}
		var req OfficeAssignRequest
		if !cowpricing.DecodeJSON(ctx, &req) {
			return
		}
		detail, err := service.OfficeAssign(ctx.Request.Context(), principal, bookingID, req)
		respondOffice(ctx, detail, err)
	})

	jobsReassign.POST("/bookings/:booking_id/reassign", func(ctx *gin.Context) {
		principal, ok := requireOfficePrincipal(ctx)
		if !ok {
			return
		}
		bookingID, ok := officeBookingIDParam(ctx)
		if !ok {
			return
		}
		var req OfficeReassignRequest
		if !cowpricing.DecodeJSON(ctx, &req) {
			return
		}
		detail, err := service.OfficeReassign(ctx.Request.Context(), principal, bookingID, req)
		respondOffice(ctx, detail, err)
	})

	jobsCancel.POST("/bookings/:booking_id/cancel", func(ctx *gin.Context) {
		principal, ok := requireOfficePrincipal(ctx)
		if !ok {
			return
		}
		bookingID, ok := officeBookingIDParam(ctx)
		if !ok {
			return
		}
		var req OfficeCancelRequest
		if !cowpricing.DecodeJSON(ctx, &req) {
			return
		}
		detail, err := service.OfficeCancel(ctx.Request.Context(), principal, bookingID, req)
		respondOffice(ctx, detail, err)
	})

	jobsRead.GET("/problems", func(ctx *gin.Context) {
		principal, ok := requireOfficePrincipal(ctx)
		if !ok {
			return
		}
		zoneID, ok := officeOptionalUUID(ctx, "zone_id")
		if !ok {
			return
		}
		from, ok := officeOptionalTime(ctx, "from")
		if !ok {
			return
		}
		to, ok := officeOptionalTime(ctx, "to")
		if !ok {
			return
		}
		before, ok := officeOptionalTime(ctx, "before")
		if !ok {
			return
		}
		beforeID, ok := officeOptionalUUID(ctx, "before_id")
		if !ok {
			return
		}
		limit, ok := officeOptionalLimit(ctx)
		if !ok {
			return
		}
		page, err := service.OfficeProblems(ctx.Request.Context(), principal, OfficeProblemsQuery{
			ZoneID:   zoneID,
			Kind:     ctx.Query("kind"),
			From:     from,
			To:       to,
			Before:   before,
			BeforeID: beforeID,
			Limit:    limit,
		})
		respondOffice(ctx, page, err)
	})

	jobsRead.GET("/driver-offer-counts", func(ctx *gin.Context) {
		principal, ok := requireOfficePrincipal(ctx)
		if !ok {
			return
		}
		from, ok := officeOptionalTime(ctx, "from")
		if !ok {
			return
		}
		to, ok := officeOptionalTime(ctx, "to")
		if !ok {
			return
		}
		zoneID, ok := officeOptionalUUID(ctx, "zone_id")
		if !ok {
			return
		}
		driverID, ok := officeOptionalUUID(ctx, "driver_id")
		if !ok {
			return
		}
		counts, err := service.OfficeDriverOfferCounts(ctx.Request.Context(), principal, OfficeOfferCountsQuery{
			From:     from,
			To:       to,
			ZoneID:   zoneID,
			DriverID: driverID,
		})
		respondOffice(ctx, counts, err)
	})

	jobsRead.GET("/driver-offers", func(ctx *gin.Context) {
		principal, ok := requireOfficePrincipal(ctx)
		if !ok {
			return
		}
		driverID, ok := officeOptionalUUID(ctx, "driver_id")
		if !ok || driverID == nil {
			if ok {
				cowpricing.WriteError(ctx, errOfficeQuery("driver_id is required."))
			}
			return
		}
		from, ok := officeOptionalTime(ctx, "from")
		if !ok {
			return
		}
		to, ok := officeOptionalTime(ctx, "to")
		if !ok {
			return
		}
		before, ok := officeOptionalTime(ctx, "before")
		if !ok {
			return
		}
		beforeID, ok := officeOptionalUUID(ctx, "before_id")
		if !ok {
			return
		}
		limit, ok := officeOptionalLimit(ctx)
		if !ok {
			return
		}
		page, err := service.OfficeDriverOffers(ctx.Request.Context(), principal, *driverID, OfficeOffersQuery{
			Outcome:  strings.TrimSpace(ctx.Query("outcome")),
			From:     from,
			To:       to,
			Before:   before,
			BeforeID: beforeID,
			Limit:    limit,
		})
		respondOffice(ctx, page, err)
	})
}

func downloadOfficeNote(
	ctx *gin.Context,
	param, invalidCode, invalidMsg, notFoundCode, notFoundMsg, pendingCode, pendingMsg, unavailCode, unavailMsg string,
	invoices InvoiceOpener,
	open func(context.Context, uuid.UUID, *uuid.UUID, uuid.UUID, uuid.UUID) (io.ReadSeekCloser, string, time.Time, error),
) {
	principal, ok := requireOfficePrincipal(ctx)
	if !ok {
		return
	}
	bookingID, ok := officeBookingIDParam(ctx)
	if !ok {
		return
	}
	noteID, err := uuid.Parse(ctx.Param(param))
	if err != nil || noteID == uuid.Nil {
		cowpricing.WriteError(ctx, officeAPIError(http.StatusBadRequest, invalidCode, invalidMsg))
		return
	}
	if invoices == nil {
		cowpricing.WriteError(ctx, officeAPIError(http.StatusServiceUnavailable, "invoice_unavailable", "Invoices are temporarily unavailable."))
		return
	}
	if principal.CPOID == nil {
		cowpricing.WriteError(ctx, officeAPIError(http.StatusForbidden, "forbidden", "Access denied."))
		return
	}
	content, name, modTime, err := open(ctx.Request.Context(), *principal.CPOID, nil, bookingID, noteID)
	switch {
	case errors.Is(err, os.ErrNotExist):
		err = officeAPIError(http.StatusNotFound, notFoundCode, notFoundMsg)
	case errors.Is(err, invoice.ErrNotReady):
		err = officeAPIError(http.StatusConflict, pendingCode, pendingMsg)
	case errors.Is(err, invoice.ErrCorrupt):
		err = officeAPIError(http.StatusConflict, unavailCode, unavailMsg)
	}
	if err != nil {
		cowpricing.WriteError(ctx, err)
		return
	}
	defer content.Close()
	ctx.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	ctx.Header("Content-Type", "application/pdf")
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("X-Content-Type-Options", "nosniff")
	http.ServeContent(ctx.Writer, ctx.Request, name, modTime, content)
}
