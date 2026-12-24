package applicantdocs_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/applicantdoc"
	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/document"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers/applicantdocs"
	scanfake "github.com/hacker14398/stampr-backend/internal/scan/fake"
	storagefake "github.com/hacker14398/stampr-backend/internal/storage/fake"
)

// All cases fail before any repo access (session/validation checks and the
// document_type allowlist check, which runs before ownership lookup), so a
// service over nil repos is safe.
func newRouter() http.Handler {
	svc := applicantdoc.NewService(nil, nil, storagefake.New(), scanfake.New(),
		document.Buckets{Raw: "raw", Clean: "clean", Quarantine: "quarantine"}, 1024, time.Minute)
	h := applicantdocs.NewHandler(svc, 1024)
	r := chi.NewRouter()
	r.Mount("/me/applicants/{id}/documents", h.ApplicantRoutes())
	return r
}

func withSession(req *http.Request) *http.Request {
	ctx := session.WithSession(req.Context(), &session.Session{ID: "sess", AccountID: uuid.New()})
	return req.WithContext(ctx)
}

func errorCode(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	var resp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp.Error.Code
}

func multipartBody(t *testing.T, fields map[string]string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if k == "file" {
			fw, err := w.CreateFormFile("file", "doc.pdf")
			if err != nil {
				t.Fatalf("create file part: %v", err)
			}
			fw.Write([]byte(v))
			continue
		}
		if err := w.WriteField(k, v); err != nil {
			t.Fatalf("write field: %v", err)
		}
	}
	w.Close()
	return &buf, w.FormDataContentType()
}

func uploadURL() string { return "/me/applicants/" + uuid.New().String() + "/documents" }
func docURL() string {
	return "/me/applicants/" + uuid.New().String() + "/documents/" + uuid.New().String()
}

func TestUploadRequiresSession(t *testing.T) {
	body, ct := multipartBody(t, map[string]string{"document_type": "passport_scan", "file": "%PDF-1.4 data"})
	req := httptest.NewRequest(http.MethodPost, uploadURL(), body)
	req.Header.Set("Content-Type", ct)
	rr := httptest.NewRecorder()
	newRouter().ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeUnauthenticated) {
		t.Fatalf("code: %q", code)
	}
}

func TestUploadMissingDocumentType(t *testing.T) {
	body, ct := multipartBody(t, map[string]string{"file": "%PDF-1.4 data"})
	req := withSession(httptest.NewRequest(http.MethodPost, uploadURL(), body))
	req.Header.Set("Content-Type", ct)
	rr := httptest.NewRecorder()
	newRouter().ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}

func TestUploadMissingFile(t *testing.T) {
	body, ct := multipartBody(t, map[string]string{"document_type": "passport_scan"})
	req := withSession(httptest.NewRequest(http.MethodPost, uploadURL(), body))
	req.Header.Set("Content-Type", ct)
	rr := httptest.NewRecorder()
	newRouter().ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
}

func TestUploadBadDocumentType(t *testing.T) {
	// Reaches the service, but the document_type allowlist check runs before any
	// repo access → 400 without touching the nil repos.
	body, ct := multipartBody(t, map[string]string{"document_type": "not_a_type", "file": "%PDF-1.4 data"})
	req := withSession(httptest.NewRequest(http.MethodPost, uploadURL(), body))
	req.Header.Set("Content-Type", ct)
	rr := httptest.NewRecorder()
	newRouter().ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}

func TestGetRequiresSession(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, docURL(), nil)
	rr := httptest.NewRecorder()
	newRouter().ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d", rr.Code)
	}
}

func TestGetInvalidDocID(t *testing.T) {
	req := withSession(httptest.NewRequest(http.MethodGet, "/me/applicants/"+uuid.New().String()+"/documents/not-a-uuid", nil))
	rr := httptest.NewRecorder()
	newRouter().ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}
