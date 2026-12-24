package server

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	apidocs "github.com/hacker14398/stampr-backend/docs/api"
	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/config"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
	applicantdocshandler "github.com/hacker14398/stampr-backend/internal/http/handlers/applicantdocs"
	applicantshandler "github.com/hacker14398/stampr-backend/internal/http/handlers/applicants"
	authhandler "github.com/hacker14398/stampr-backend/internal/http/handlers/auth"
	bookingshandler "github.com/hacker14398/stampr-backend/internal/http/handlers/bookings"
	cataloguehandler "github.com/hacker14398/stampr-backend/internal/http/handlers/catalogue"
	documentshandler "github.com/hacker14398/stampr-backend/internal/http/handlers/documents"
	mehandler "github.com/hacker14398/stampr-backend/internal/http/handlers/me"
	paymentshandler "github.com/hacker14398/stampr-backend/internal/http/handlers/payments"
	httpmw "github.com/hacker14398/stampr-backend/internal/http/middleware"
	"github.com/hacker14398/stampr-backend/internal/http/response"
	"github.com/hacker14398/stampr-backend/internal/observability"
)

// Server wraps the HTTP server and its runtime dependencies.
type Server struct {
	cfg           *config.Config
	logger        *slog.Logger
	pool          *pgxpool.Pool
	rdb           *redis.Client
	sessions      *session.Store
	auth          *authhandler.Handler
	me            *mehandler.Handler
	applicants    *applicantshandler.Handler
	catalogue     *cataloguehandler.Handler
	bookings      *bookingshandler.Handler
	payments      *paymentshandler.Handler
	documents     *documentshandler.Handler
	applicantDocs *applicantdocshandler.Handler
	router        chi.Router
}

// New wires the chi router with base middleware and health routes.
//
// Feature route groups are mounted in buildRouter as they are built.
func New(cfg *config.Config, logger *slog.Logger, pool *pgxpool.Pool, rdb *redis.Client, sessions *session.Store, auth *authhandler.Handler, me *mehandler.Handler, applicants *applicantshandler.Handler, catalogue *cataloguehandler.Handler, bookings *bookingshandler.Handler, payments *paymentshandler.Handler, documents *documentshandler.Handler, applicantDocs *applicantdocshandler.Handler) *Server {
	s := &Server{cfg: cfg, logger: logger, pool: pool, rdb: rdb, sessions: sessions, auth: auth, me: me, applicants: applicants, catalogue: catalogue, bookings: bookings, payments: payments, documents: documents, applicantDocs: applicantDocs}
	s.router = s.buildRouter()
	return s
}

// Handler returns the router (for tests and for embedding).
func (s *Server) Handler() http.Handler { return s.router }

func (s *Server) buildRouter() chi.Router {
	r := chi.NewRouter()

	// Envelope 404/405 for unknown routes (set before mounting so subrouters
	// inherit them).
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		handlers.WriteAPIError(w, r, apierr.NotFound("route not found"))
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		handlers.WriteAPIError(w, r, apierr.MethodNotAllowed())
	})

	origins := httpmw.NewOrigins(s.cfg.CORSAllowedOrigins)
	// Config validation already parsed these; an error here is impossible.
	trusted, _ := httpmw.ParseTrustedProxies(s.cfg.TrustedProxyCIDRs)

	// Order matters (TECHNICAL-DESIGN §6.4): request id → client IP → access
	// log → recover → security headers → CORS → CSRF → body limit. The logger
	// wraps the recoverer so it records (and logs the cause of) its 500s.
	r.Use(httpmw.RequestID)
	r.Use(httpmw.ClientIP(trusted))
	r.Use(observability.RequestLogger(s.logger, "/healthz", "/readyz"))
	r.Use(httpmw.Recoverer)
	r.Use(httpmw.SecurityHeaders(!s.cfg.IsDev()))
	r.Use(httpmw.CORS(origins, isWebhook))
	r.Use(httpmw.CSRF(httpmw.CSRFConfig{
		Allowed:            origins,
		SessionCookie:      s.cfg.SessionCookieName,
		AllowMissingOrigin: s.cfg.IsDev(),
		Exempt:             isWebhook,
	}))
	r.Use(httpmw.MaxBodyBytes(httpmw.DefaultJSONBodyLimit, s.uploadBodyLimit))

	// Liveness and readiness probes. No auth.
	r.Get("/healthz", s.handleLiveness)
	r.Get("/readyz", s.handleReadiness)

	// The API contract, for the app team's contract test.
	r.Get("/openapi.yaml", handleOpenAPI)

	// API routes — session loader runs for all /api/v1 handlers.
	r.Route("/api/v1", func(r chi.Router) {
		// Nothing under /api/v1 is cacheable except the public catalogue.
		r.Use(httpmw.NoStore(isPublicCatalogue))
		if s.sessions != nil {
			r.Use(session.Load(s.sessions))
		}
		if s.auth != nil {
			r.Mount("/auth", s.auth.Routes())
		}
		// Public catalogue — no auth. Mounted outside the RequireAuth group;
		// session.Load above still runs but is ignored by these handlers.
		if s.catalogue != nil {
			r.Mount("/destinations", s.catalogue.Routes())
		}
		// Razorpay webhook — no session auth; authenticated by HMAC over the raw
		// body inside the handler (spec §7.2). Mounted outside RequireAuth, and
		// exempt from CORS and CSRF (server to server).
		if s.payments != nil {
			r.Mount("/webhooks/razorpay", s.payments.WebhookRoutes())
		}
		if s.me != nil || s.applicants != nil || s.bookings != nil || s.payments != nil || s.documents != nil {
			r.Group(func(r chi.Router) {
				r.Use(session.RequireAuth(s.sessions))
				if s.bookings != nil {
					r.Mount("/bookings", s.bookings.BookingRoutes())
					// /applications is composed here (not a single Mount) because the
					// application-detail handler (bookings) and the document
					// sub-routes (documents) are owned by different packages.
					r.Route("/applications", func(ar chi.Router) {
						ar.Get("/{id}", s.bookings.GetApplication)
						ar.Get("/{id}/status-history", s.bookings.StatusHistory)
						// HTML, not JSON: its own CSP (inline styles only, framable by
						// the web app origins).
						ar.With(httpmw.HTMLPreviewCSP(s.cfg.CORSAllowedOrigins)).Get("/{id}/preview", s.bookings.Preview)
						if s.documents != nil {
							ar.Post("/{id}/documents", s.documents.Upload)
							ar.Get("/{id}/documents", s.documents.ListForApplication)
						}
					})
				}
				if s.documents != nil {
					r.Mount("/documents", s.documents.DocumentRoutes())
				}
				if s.payments != nil {
					r.Mount("/payments", s.payments.Routes())
				}
				if s.applicants != nil {
					// Mount the more specific path first so it is not shadowed by
					// the /me subrouter's catch-all. Composed (not a single Mount)
					// so the applicant-detail handler (applicants) and the document
					// sub-routes (applicantDocs) — different packages — can share it.
					r.Route("/me/applicants", func(ar chi.Router) {
						ar.Get("/", s.applicants.List)
						ar.Post("/", s.applicants.Create)
						ar.Get("/{id}", s.applicants.Get)
						ar.Patch("/{id}", s.applicants.Update)
						ar.Delete("/{id}", s.applicants.Delete)
						if s.applicantDocs != nil {
							ar.Mount("/{id}/documents", s.applicantDocs.ApplicantRoutes())
						}
					})
				}
				if s.me != nil {
					r.Mount("/me", s.me.Routes())
				}
			})
		}
	})

	return r
}

// isWebhook matches server-to-server webhook routes (no CORS, no CSRF; they
// authenticate by signature).
func isWebhook(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/api/v1/webhooks/")
}

// isPublicCatalogue matches the catalogue reads, which carry no account data
// and are meant to be cached (TECHNICAL-DESIGN §6.2).
func isPublicCatalogue(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	return r.URL.Path == "/api/v1/destinations" || strings.HasPrefix(r.URL.Path, "/api/v1/destinations/")
}

// uploadPath matches the two multipart upload routes.
var uploadPath = regexp.MustCompile(`^/api/v1/(applications|me/applicants)/[^/]+/documents/?$`)

// uploadBodyLimit lifts the 1 MiB JSON cap for multipart uploads to the
// configured file limit plus framing headroom (the handlers enforce the exact
// file limit themselves).
func (s *Server) uploadBodyLimit(r *http.Request) int64 {
	if r.Method == http.MethodPost && uploadPath.MatchString(r.URL.Path) {
		return s.cfg.MaxUploadBytes + 1<<20
	}
	return 0
}

// handleOpenAPI serves the embedded OpenAPI contract.
func handleOpenAPI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(apidocs.OpenAPI)
}

// handleLiveness returns 200 as long as the process is running.
func (s *Server) handleLiveness(w http.ResponseWriter, _ *http.Request) {
	response.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleReadiness returns 200 only when Postgres and Redis are reachable,
// otherwise 503. Used by load balancers / orchestrators to gate traffic.
func (s *Server) handleReadiness(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	checks := map[string]string{"postgres": "ok", "redis": "ok"}
	ready := true

	if err := s.pool.Ping(ctx); err != nil {
		checks["postgres"] = "error"
		ready = false
	}
	if err := s.rdb.Ping(ctx).Err(); err != nil {
		checks["redis"] = "error"
		ready = false
	}

	status := http.StatusOK
	state := "ready"
	if !ready {
		status = http.StatusServiceUnavailable
		state = "not_ready"
	}

	response.WriteJSON(w, status, map[string]any{"status": state, "checks": checks})
}

// Run starts the HTTP server and blocks until ctx is cancelled or a fatal error occurs.
func (s *Server) Run(ctx context.Context) error {
	srv := &http.Server{
		Addr:              fmt.Sprintf(":%s", s.cfg.Port),
		Handler:           s.router,
		ReadHeaderTimeout: 10 * time.Second, // slowloris guard (gosec G112)
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		slog.Info("shutting down server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}
