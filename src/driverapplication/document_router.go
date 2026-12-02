package driverapplication

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/gin-gonic/gin"
)

const (
	// maxUploadBytes bounds a whole upload request: two 5 MiB files plus
	// form fields and multipart framing.
	maxUploadBytes    int64 = 2*MaxDocumentFileBytes + 64*1024
	maxFormFieldBytes       = 64
)

var errUploadBody = apiError(http.StatusBadRequest, "invalid_request", "The upload must be multipart/form-data with fields expected_version, number, aadhaar_last4, expiry_date and files front, back.")

func registerDocumentRoutes(routes *gin.RouterGroup, service *Service) {
	routes.GET("/documents", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		view, err := service.ListOwnDocuments(ctx.Request.Context(), principal)
		respond(ctx, http.StatusOK, view, err)
	})
	routes.PUT("/documents/:doc_type", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		request, err := readUpload(ctx)
		if err != nil {
			writeError(ctx, err)
			return
		}
		view, err := service.UploadOwnDocument(ctx.Request.Context(), principal, ctx.Param("doc_type"), request)
		respond(ctx, http.StatusOK, view, err)
	})
	routes.DELETE("/documents/:doc_type", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		var request VersionRequest
		if !decode(ctx, &request) {
			return
		}
		view, err := service.DeleteOwnDocument(ctx.Request.Context(), principal, ctx.Param("doc_type"), request)
		respond(ctx, http.StatusOK, view, err)
	})
	routes.GET("/documents/:doc_type/files/:side", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			return
		}
		file, err := service.OwnDocumentFile(ctx.Request.Context(), principal, ctx.Param("doc_type"), ctx.Param("side"))
		if err != nil {
			writeError(ctx, err)
			return
		}
		WriteDocumentFile(ctx, file)
	})
}

// WriteDocumentFile sends a decrypted document as a download. CPO route
// handlers use it too.
func WriteDocumentFile(ctx *gin.Context, file DocumentFile) {
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("X-Content-Type-Options", "nosniff")
	ctx.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	ctx.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.FileName}))
	ctx.Data(http.StatusOK, file.ContentType, file.Content)
}

// readUpload parses a strict multipart upload: only the named fields, each at
// most once, each file at most 5 MiB.
func readUpload(ctx *gin.Context) (UploadDocumentRequest, error) {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, maxUploadBytes)
	reader, err := ctx.Request.MultipartReader()
	if err != nil {
		return UploadDocumentRequest{}, errUploadBody
	}
	var request UploadDocumentRequest
	seen := map[string]bool{}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if strings.Contains(err.Error(), "http: request body too large") {
				return UploadDocumentRequest{}, apiError(http.StatusRequestEntityTooLarge, "invalid_request", "The upload is too large; each file may be at most 5 MiB.")
			}
			return UploadDocumentRequest{}, errUploadBody
		}
		name := part.FormName()
		if seen[name] {
			part.Close()
			return UploadDocumentRequest{}, apiError(http.StatusBadRequest, "invalid_request", "The field "+name+" was sent more than once.")
		}
		seen[name] = true
		switch name {
		case "front", "back":
			content, err := io.ReadAll(io.LimitReader(part, MaxDocumentFileBytes+1))
			part.Close()
			if err != nil {
				if strings.Contains(err.Error(), "http: request body too large") {
					return UploadDocumentRequest{}, apiError(http.StatusRequestEntityTooLarge, "invalid_request", "The upload is too large; each file may be at most 5 MiB.")
				}
				return UploadDocumentRequest{}, errUploadBody
			}
			if len(content) > MaxDocumentFileBytes {
				return UploadDocumentRequest{}, invalidDocument(name, "the file is larger than 5 MiB")
			}
			input := &DocumentFileInput{Content: content}
			if name == "front" {
				request.Front = input
			} else {
				request.Back = input
			}
		case "expected_version", "number", "aadhaar_last4", "expiry_date":
			if part.FileName() != "" {
				part.Close()
				return UploadDocumentRequest{}, errUploadBody
			}
			raw, err := io.ReadAll(io.LimitReader(part, maxFormFieldBytes+1))
			part.Close()
			if err != nil || len(raw) > maxFormFieldBytes {
				return UploadDocumentRequest{}, errUploadBody
			}
			value := string(raw)
			switch name {
			case "expected_version":
				version, ok := parseVersion(value)
				if !ok {
					return UploadDocumentRequest{}, errMissingVersion
				}
				request.ExpectedVersion = &version
			case "number":
				request.Number = value
			case "aadhaar_last4":
				request.AadhaarLast4 = value
			case "expiry_date":
				request.ExpiryDate = value
			}
		default:
			part.Close()
			return UploadDocumentRequest{}, apiError(http.StatusBadRequest, "invalid_request", "Unknown upload field "+name+".")
		}
	}
	return request, nil
}

func parseVersion(value string) (int64, bool) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 19 {
		return 0, false
	}
	var result int64
	for _, digit := range value {
		if digit < '0' || digit > '9' {
			return 0, false
		}
		next := result*10 + int64(digit-'0')
		if next < result {
			return 0, false
		}
		result = next
	}
	return result, true
}
