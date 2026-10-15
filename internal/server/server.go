package server

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/itachi47/stampr-backend/internal/auth/session"
	"github.com/itachi47/stampr-backend/internal/config"
	applicantdocshandler "github.com/itachi47/stampr-backend/internal/http/handlers/applicantdocs"
	applicantshandler "github.com/itachi47/stampr-backend/internal/http/handlers/applicants"
	authhandler "github.com/itachi47/stampr-backend/internal/http/handlers/auth"
	bookingshandler "github.com/itachi47/stampr-backend/internal/http/handlers/bookings"
	cataloguehandler "github.com/itachi47/stampr-backend/internal/http/handlers/catalogue"
	documentshandler "github.com/itachi47/stampr-backend/internal/http/handlers/documents"
	mehandler "github.com/itachi47/stampr-backend/internal/http/handlers/me"
	paymentshandler "github.com/itachi47/stampr-backend/internal/http/handlers/payments"
	"github.com/itachi47/stampr-backend/internal/http/response"
	"github.com/itachi47/stampr-backend/internal/observability"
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

func (s *Server) buildRouter() chi.Router {
	r := chi.NewRouter()

	// Order matters: request ID first so it's available to the logger; the
	// access logger wraps (and therefore records) the recoverer's 500s.
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(observability.RequestLogger(s.logger, "/healthz", "/readyz"))
	r.Use(middleware.Recoverer)

	// Liveness and readiness probes. No auth.
	r.Get("/healthz", s.handleLiveness)
	r.Get("/readyz", s.handleReadiness)

	// API routes — session loader runs for all /api/v1 handlers.
	r.Route("/api/v1", func(r chi.Router) {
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
		// body inside the handler (spec §7.2). Mounted outside RequireAuth.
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
						ar.Get("/{id}/preview", s.bookings.Preview)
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
		Addr:         fmt.Sprintf(":%s", s.cfg.Port),
		Handler:      s.router,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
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
