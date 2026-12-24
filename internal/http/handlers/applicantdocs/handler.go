// Package applicantdocs serves an applicant's identity documents, nested under
// /api/v1/me/applicants/{id}/documents (spec §5.6). All routes assume
// session.RequireAuth ran upstream.
package applicantdocs

import (
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/applicantdoc"
	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
	"github.com/hacker14398/stampr-backend/internal/http/response"
)

// multipartHeadroom is the framing slack added over the file-size limit for the
// coarse request-body cap; the service enforces the precise per-file limit.
const multipartHeadroom = 1 << 20 // 1 MiB

// Handler serves applicant-document routes.
type Handler struct {
	svc      *applicantdoc.Service
	maxBytes int64
}

// NewHandler returns the applicant-documents handler.
func NewHandler(svc *applicantdoc.Service, maxBytes int64) *Handler {
	return &Handler{svc: svc, maxBytes: maxBytes}
}

// ApplicantRoutes mounts the routes under /me/applicants/{id}/documents. The
// parent {id} (applicant) param is propagated from the mount point.
func (h *Handler) ApplicantRoutes() chi.Router {
	r := chi.NewRouter()
	r.Post("/", h.Upload)
	r.Get("/", h.List)
	r.Get("/{doc_id}", h.Get)
	r.Get("/{doc_id}/download-url", h.DownloadURL)
	r.Delete("/{doc_id}", h.Delete)
	return r
}

// Upload handles POST /me/applicants/{id}/documents (multipart/form-data).
func (h *Handler) Upload(w http.ResponseWriter, r *http.Request) {
	accountID, applicantID, ok := h.applicantScope(w, r)
	if !ok {
		return
	}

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

	doc, err := h.svc.Upload(r.Context(), accountID, applicantID, applicantdoc.UploadInput{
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

// List handles GET /me/applicants/{id}/documents.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	accountID, applicantID, ok := h.applicantScope(w, r)
	if !ok {
		return
	}
	docs, err := h.svc.List(r.Context(), accountID, applicantID)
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

// Get handles GET /me/applicants/{id}/documents/{doc_id}.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	accountID, docID, ok := h.docScope(w, r)
	if !ok {
		return
	}
	d, err := h.svc.Get(r.Context(), accountID, docID)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, toDocResponse(d))
}

// DownloadURL handles GET /me/applicants/{id}/documents/{doc_id}/download-url.
func (h *Handler) DownloadURL(w http.ResponseWriter, r *http.Request) {
	accountID, docID, ok := h.docScope(w, r)
	if !ok {
		return
	}
	res, err := h.svc.DownloadURL(r.Context(), accountID, docID)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, map[string]any{
		"download_url": res.URL,
		"expires_at":   res.ExpiresAt.Format(time.RFC3339),
	})
}

// Delete handles DELETE /me/applicants/{id}/documents/{doc_id}.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	accountID, docID, ok := h.docScope(w, r)
	if !ok {
		return
	}
	if err := h.svc.Delete(r.Context(), accountID, docID); err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// applicantScope resolves the account and the {id} (applicant) path param.
func (h *Handler) applicantScope(w http.ResponseWriter, r *http.Request) (accountID, applicantID uuid.UUID, ok bool) {
	accountID, ok = session.AccountIDFromContext(r.Context())
	if !ok {
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return uuid.Nil, uuid.Nil, false
	}
	applicantID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		handlers.WriteAPIError(w, r, apierr.ValidationFailed("invalid applicant id", nil))
		return uuid.Nil, uuid.Nil, false
	}
	return accountID, applicantID, true
}

// docScope resolves the account and the {doc_id} path param.
func (h *Handler) docScope(w http.ResponseWriter, r *http.Request) (accountID, docID uuid.UUID, ok bool) {
	accountID, ok = session.AccountIDFromContext(r.Context())
	if !ok {
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return uuid.Nil, uuid.Nil, false
	}
	docID, err := uuid.Parse(chi.URLParam(r, "doc_id"))
	if err != nil {
		handlers.WriteAPIError(w, r, apierr.ValidationFailed("invalid document id", nil))
		return uuid.Nil, uuid.Nil, false
	}
	return accountID, docID, true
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
	ApplicantID      string  `json:"applicant_id"`
	DocumentType     string  `json:"document_type"`
	OriginalFilename string  `json:"original_filename"`
	MimeType         string  `json:"mime_type"`
	FileSizeBytes    int64   `json:"file_size_bytes"`
	ScanStatus       string  `json:"scan_status"`
	OCRStatus        string  `json:"ocr_status"`
	UploadedAt       string  `json:"uploaded_at"`
	ScanCompletedAt  *string `json:"scan_completed_at,omitempty"`
}

func toDocResponse(d *domain.ApplicantDocument) docResponse {
	resp := docResponse{
		ID:               d.ID.String(),
		ApplicantID:      d.ApplicantID.String(),
		DocumentType:     string(d.DocumentType),
		OriginalFilename: d.OriginalFilename,
		MimeType:         d.MimeType,
		FileSizeBytes:    d.FileSizeBytes,
		ScanStatus:       string(d.ScanStatus),
		OCRStatus:        string(d.OCRStatus),
		UploadedAt:       d.UploadedAt.UTC().Format(time.RFC3339),
	}
	if d.ScanCompletedAt != nil {
		s := d.ScanCompletedAt.UTC().Format(time.RFC3339)
		resp.ScanCompletedAt = &s
	}
	return resp
}
