// Package documents serves the authenticated account's application documents:
// upload under /api/v1/applications/{id}/documents and manage under
// /api/v1/documents/{id} (spec §5.6). All routes assume session.RequireAuth ran
// upstream. This is the repo's first multipart/form-data handling.
package documents

import (
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/document"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
	"github.com/hacker14398/stampr-backend/internal/http/response"
)

// multipartHeadroom is the framing slack added over the file-size limit for the
// coarse request-body cap; the service enforces the precise per-file limit.
const multipartHeadroom = 1 << 20 // 1 MiB

// Handler serves document routes.
type Handler struct {
	svc      *document.Service
	maxBytes int64
}

// NewHandler returns the documents handler.
func NewHandler(svc *document.Service, maxBytes int64) *Handler {
	return &Handler{svc: svc, maxBytes: maxBytes}
}

// DocumentRoutes mounts /documents (document-by-id operations).
func (h *Handler) DocumentRoutes() chi.Router {
	r := chi.NewRouter()
	r.Get("/{id}", h.Get)
	r.Get("/{id}/download-url", h.DownloadURL)
	r.Delete("/{id}", h.Delete)
	return r
}

// Upload handles POST /api/v1/applications/{id}/documents (multipart/form-data).
func (h *Handler) Upload(w http.ResponseWriter, r *http.Request) {
	accountID, ok := session.AccountIDFromContext(r.Context())
	if !ok {
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return
	}
	applicationID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		handlers.WriteAPIError(w, r, apierr.ValidationFailed("invalid application id", nil))
		return
	}

	// Coarse DoS cap; the service enforces the exact per-file limit → 413.
	r.Body = http.MaxBytesReader(w, r.Body, h.maxBytes+multipartHeadroom)
	if err := r.ParseMultipartForm(h.maxBytes); err != nil { // #nosec G120 -- body capped by MaxBytesReader above
		handlers.WriteAPIError(w, r, multipartError(err))
		return
	}

	docType := r.FormValue("document_type")
	if docType == "" {
		handlers.WriteAPIError(w, r, apierr.ValidationFailed("document_type is required",
			[]apierr.FieldDetail{{Field: "document_type", Issue: "required"}}))
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		handlers.WriteAPIError(w, r, apierr.ValidationFailed("a file part is required",
			[]apierr.FieldDetail{{Field: "file", Issue: "required"}}))
		return
	}
	defer file.Close()

	doc, err := h.svc.Upload(r.Context(), accountID, applicationID, document.UploadInput{
		DocumentType: docType,
		Filename:     header.Filename,
		DeclaredMIME: header.Header.Get("Content-Type"),
		Size:         header.Size,
		Content:      file,
	})
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusCreated, toDocResponse(doc))
}

// ListForApplication handles GET /api/v1/applications/{id}/documents.
func (h *Handler) ListForApplication(w http.ResponseWriter, r *http.Request) {
	accountID, ok := session.AccountIDFromContext(r.Context())
	if !ok {
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return
	}
	applicationID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		handlers.WriteAPIError(w, r, apierr.ValidationFailed("invalid application id", nil))
		return
	}
	docs, err := h.svc.List(r.Context(), accountID, applicationID)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	out := make([]docResponse, 0, len(docs))
	for _, d := range docs {
		out = append(out, toDocResponse(d))
	}
	response.WriteJSON(w, http.StatusOK, map[string]any{"documents": out})
}

// Get handles GET /api/v1/documents/{id}.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	accountID, id, ok := scope(w, r)
	if !ok {
		return
	}
	d, err := h.svc.Get(r.Context(), accountID, id)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, toDocResponse(d))
}

// DownloadURL handles GET /api/v1/documents/{id}/download-url.
func (h *Handler) DownloadURL(w http.ResponseWriter, r *http.Request) {
	accountID, id, ok := scope(w, r)
	if !ok {
		return
	}
	res, err := h.svc.DownloadURL(r.Context(), accountID, id)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, map[string]any{
		"download_url": res.URL,
		"expires_at":   res.ExpiresAt.Format(time.RFC3339),
	})
}

// Delete handles DELETE /api/v1/documents/{id}.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	accountID, id, ok := scope(w, r)
	if !ok {
		return
	}
	if err := h.svc.Delete(r.Context(), accountID, id); err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// scope resolves the authenticated account and the {id} path param.
func scope(w http.ResponseWriter, r *http.Request) (accountID, id uuid.UUID, ok bool) {
	accountID, ok = session.AccountIDFromContext(r.Context())
	if !ok {
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return uuid.Nil, uuid.Nil, false
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		handlers.WriteAPIError(w, r, apierr.ValidationFailed("invalid id", nil))
		return uuid.Nil, uuid.Nil, false
	}
	return accountID, id, true
}

// multipartError maps a request-body-too-large error to 413, else 400.
func multipartError(err error) *apierr.Error {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return apierr.PayloadTooLarge("uploaded file exceeds the size limit")
	}
	return apierr.ValidationFailed("invalid multipart form", nil)
}

// --- response model ---

type docResponse struct {
	ID               string  `json:"id"`
	ApplicationID    string  `json:"application_id"`
	DocumentType     string  `json:"document_type"`
	OriginalFilename string  `json:"original_filename"`
	MimeType         string  `json:"mime_type"`
	FileSizeBytes    int64   `json:"file_size_bytes"`
	ScanStatus       string  `json:"scan_status"`
	UploadedAt       string  `json:"uploaded_at"`
	ScanCompletedAt  *string `json:"scan_completed_at,omitempty"`
}

func toDocResponse(d *domain.ApplicationDocument) docResponse {
	resp := docResponse{
		ID:               d.ID.String(),
		ApplicationID:    d.ApplicationID.String(),
		DocumentType:     string(d.DocumentType),
		OriginalFilename: d.OriginalFilename,
		MimeType:         d.MimeType,
		FileSizeBytes:    d.FileSizeBytes,
		ScanStatus:       string(d.ScanStatus),
		UploadedAt:       d.UploadedAt.UTC().Format(time.RFC3339),
	}
	if d.ScanCompletedAt != nil {
		s := d.ScanCompletedAt.UTC().Format(time.RFC3339)
		resp.ScanCompletedAt = &s
	}
	return resp
}
