package driverduty

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	// maxUploadBytes bounds a whole document upload: two 5 MiB files plus
	// the text fields and multipart framing.
	maxUploadBytes int64 = 2*MaxDocumentFileBytes + 64*1024
	// maxFormFieldBytes bounds one text field. A 100-character label can be
	// up to 400 bytes of UTF-8.
	maxFormFieldBytes = 512
)

var (
	errUploadBody     = apiError(http.StatusBadRequest, "invalid_request", "The upload must be multipart/form-data with text fields label, doc_type, number, aadhaar_last4, expiry_date and files front, back.")
	errUploadTooLarge = apiError(http.StatusRequestEntityTooLarge, "invalid_request", "The upload is too large; each file may be at most 5 MiB.")
)

// registerOnboardingRoutes mounts the CPO create, details and document routes.
func registerOnboardingRoutes(driversRead, driversManage *gin.RouterGroup, service *Service) {
	driversManage.POST("/drivers", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		var req CreateDriverRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		detail, err := service.CreateDriver(ctx.Request.Context(), principal, req)
		respondStatus(ctx, http.StatusCreated, detail, err)
	})

	driversManage.PUT("/drivers/:driver_id/details", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		driverID, ok := DriverIDParam(ctx)
		if !ok {
			return
		}
		var req UpdateDriverDetailsRequest
		if !DecodeJSON(ctx, &req) {
			return
		}
		detail, err := service.UpdateDriverDetails(ctx.Request.Context(), principal, driverID, req)
		respond(ctx, detail, err)
	})

	driversRead.GET("/drivers/:driver_id/documents", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		driverID, ok := DriverIDParam(ctx)
		if !ok {
			return
		}
		list, err := service.ListDriverDocuments(ctx.Request.Context(), principal, driverID)
		respond(ctx, list, err)
	})

	driversManage.POST("/drivers/:driver_id/documents", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		driverID, ok := DriverIDParam(ctx)
		if !ok {
			return
		}
		req, err := readDocumentUpload(ctx)
		if err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.UploadDriverDocument(ctx.Request.Context(), principal, driverID, req)
		respondStatus(ctx, http.StatusCreated, view, err)
	})

	driversManage.DELETE("/drivers/:driver_id/documents/:document_id", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		driverID, ok := DriverIDParam(ctx)
		if !ok {
			return
		}
		documentID, ok := documentIDParam(ctx)
		if !ok {
			return
		}
		if err := service.DeleteDriverDocument(ctx.Request.Context(), principal, driverID, documentID); err != nil {
			writeError(ctx, err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})

	driversRead.GET("/drivers/:driver_id/documents/:document_id/files/:side", func(ctx *gin.Context) {
		principal, ok := auth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		driverID, ok := DriverIDParam(ctx)
		if !ok {
			return
		}
		documentID, ok := documentIDParam(ctx)
		if !ok {
			return
		}
		file, err := service.DriverDocumentFile(ctx.Request.Context(), principal, driverID, documentID, ctx.Param("side"))
		if err != nil {
			writeError(ctx, err)
			return
		}
		writeDocumentFile(ctx, file)
	})
}

func respondStatus(ctx *gin.Context, status int, body any, err error) {
	if err != nil {
		writeError(ctx, err)
		return
	}
	ctx.JSON(status, body)
}

// documentIDParam reads :document_id. A value that is not a UUID answers 404
// document_not_found.
func documentIDParam(ctx *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(ctx.Param("document_id"))
	if err != nil || id == uuid.Nil {
		writeError(ctx, errDocumentNotFound)
		return uuid.Nil, false
	}
	return id, true
}

// writeDocumentFile sends a decrypted file as a download that a browser will
// not render or run in the portal's origin.
func writeDocumentFile(ctx *gin.Context, file DriverDocumentFile) {
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("X-Content-Type-Options", "nosniff")
	ctx.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	ctx.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.FileName}))
	ctx.Data(http.StatusOK, file.ContentType, file.Content)
}

func isBodyTooLarge(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr) || strings.Contains(err.Error(), "http: request body too large")
}

// readDocumentUpload parses a strict multipart upload: only the named fields,
// each at most once, text fields as plain parts, each file at most 5 MiB.
// Field values are checked by UploadDriverDocument.
func readDocumentUpload(ctx *gin.Context) (UploadDriverDocumentRequest, error) {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, maxUploadBytes)
	reader, err := ctx.Request.MultipartReader()
	if err != nil {
		return UploadDriverDocumentRequest{}, errUploadBody
	}
	var req UploadDriverDocumentRequest
	seen := map[string]bool{}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if isBodyTooLarge(err) {
				return UploadDriverDocumentRequest{}, errUploadTooLarge
			}
			return UploadDriverDocumentRequest{}, errUploadBody
		}
		name := part.FormName()
		if seen[name] {
			part.Close()
			return UploadDriverDocumentRequest{}, apiError(http.StatusBadRequest, "invalid_request", "The field "+name+" was sent more than once.")
		}
		seen[name] = true
		switch name {
		case SideFront, SideBack:
			content, err := io.ReadAll(io.LimitReader(part, MaxDocumentFileBytes+1))
			part.Close()
			if err != nil {
				if isBodyTooLarge(err) {
					return UploadDriverDocumentRequest{}, errUploadTooLarge
				}
				return UploadDriverDocumentRequest{}, errUploadBody
			}
			if len(content) > MaxDocumentFileBytes {
				return UploadDriverDocumentRequest{}, invalidDocument(name, "the file is larger than 5 MiB")
			}
			input := &DocumentFileInput{Content: content}
			if name == SideFront {
				req.Front = input
			} else {
				req.Back = input
			}
		case "label", "doc_type", "number", "aadhaar_last4", "expiry_date":
			if part.FileName() != "" {
				part.Close()
				return UploadDriverDocumentRequest{}, errUploadBody
			}
			raw, err := io.ReadAll(io.LimitReader(part, maxFormFieldBytes+1))
			part.Close()
			if err != nil {
				if isBodyTooLarge(err) {
					return UploadDriverDocumentRequest{}, errUploadTooLarge
				}
				return UploadDriverDocumentRequest{}, errUploadBody
			}
			if len(raw) > maxFormFieldBytes {
				return UploadDriverDocumentRequest{}, invalidDocument(name, "the value is too long")
			}
			value := string(raw)
			switch name {
			case "label":
				req.Label = value
			case "doc_type":
				req.DocType = value
			case "number":
				req.Number = value
			case "aadhaar_last4":
				req.AadhaarLast4 = value
			case "expiry_date":
				req.ExpiryDate = value
			}
		default:
			part.Close()
			return UploadDriverDocumentRequest{}, apiError(http.StatusBadRequest, "invalid_request", "Unknown upload field "+name+".")
		}
	}
	return req, nil
}
