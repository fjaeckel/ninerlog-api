package main

import (
	"database/sql"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/api/handlers"
	"github.com/fjaeckel/ninerlog-api/internal/api/middleware"
	"github.com/fjaeckel/ninerlog-api/internal/repository/postgres"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/fjaeckel/ninerlog-api/internal/updatecheck"
	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// newRouter builds the Gin engine with the global middleware chain, /health
// and, unless METRICS_ENABLED=false, /metrics.
func newRouter(cfg config, db *sql.DB, a *app) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()

	// Metrics & recovery — first in the middleware chain.
	metricsEnabled := os.Getenv("METRICS_ENABLED") != "false" // default: true
	if metricsEnabled {
		router.Use(middleware.MetricsMiddleware())
	}
	router.Use(middleware.RecoveryWithMetrics())

	// Structured access log: one JSON line per request. nil selects the
	// default logger configured by logging.Setup.
	router.Use(middleware.LoggerMiddleware(nil))

	// Trust proxy headers (X-Real-IP, X-Forwarded-For) from nginx.
	if err := router.SetTrustedProxies([]string{"127.0.0.1", "::1", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}); err != nil {
		fatal("failed to set trusted proxies", "error", err)
	}
	router.ForwardedByClientIP = true
	router.RemoteIPHeaders = []string{"X-Real-IP", "X-Forwarded-For"}

	router.Use(cors.New(cors.Config{
		AllowOrigins:     cfg.corsOrigins,
		AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Authorization", middleware.HeaderIdempotencyKey},
		ExposeHeaders:    []string{"Content-Length", "Content-Disposition", middleware.HeaderIdempotencyReplayed, "Retry-After", handlers.HeaderCrewEntriesRenamed},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	}))

	router.Use(middleware.SecurityHeadersMiddleware())

	// Request body size limit for multipart uploads (10 MB)
	router.MaxMultipartMemory = 10 << 20

	// Cap request bodies: 1 MB non-multipart, 12 MB multipart, 200 MiB for
	// backup restores.
	router.Use(middleware.MaxBodyBytesMiddleware(1<<20, 12<<20, map[string]int64{
		"/users/me/data": maxBackupBodyBytes,
		"/imports/json":  maxBackupBodyBytes,
	}))

	// Health check with DB connectivity.
	router.GET("/health", func(c *gin.Context) {
		if err := db.Ping(); err != nil {
			if metricsEnabled {
				middleware.HealthCheckStatus.Set(0)
			}
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"status":   "unhealthy",
				"database": "unreachable",
			})
			return
		}
		if metricsEnabled {
			middleware.HealthCheckStatus.Set(1)
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	// Prometheus metrics endpoint (no auth required, alongside /health)
	if metricsEnabled {
		middleware.RegisterAppMetrics(updatecheck.RunningVersion(), a.startedAt)
		prometheus.MustRegister(middleware.NewDBStatsCollector(db))

		router.GET("/metrics", gin.WrapH(promhttp.Handler()))
		slog.Info("Prometheus metrics enabled at /metrics")
	}
	return router
}

// registerAPI installs the /api/v1 middleware chain, constructs the
// idempotency, deletion and unverified-account services into a, and registers
// every route from the OpenAPI specification.
func registerAPI(router *gin.Engine, db *sql.DB, a *app) {
	api := router.Group("/api/v1")

	// 15s deadline on every request context; backup export and restore get
	// handlers.UserDataRequestBudget.
	api.Use(middleware.RequestTimeoutWithOverrides(15*time.Second, map[string]time.Duration{
		"/users/me/data": handlers.UserDataRequestBudget,
		"/exports/json":  handlers.UserDataRequestBudget,
		"/imports/json":  handlers.UserDataRequestBudget,
	}))

	// Client details for session records.
	api.Use(middleware.DeviceContext())

	// Centralized auth middleware — all routes require auth except explicit public paths
	api.Use(middleware.AuthMiddlewareWithState(a.jwtManager, []string{
		"/auth/register",
		"/auth/login",
		"/auth/providers",
		// OIDC login flow.
		"/auth/oidc/authorize",
		"/auth/oidc/callback",
		"/auth/oidc/exchange",
		"/auth/refresh",
		"/auth/logout",
		"/auth/2fa/login",
		"/auth/password-reset-request",
		"/auth/password-reset",
		"/auth/verify-email",
		"/auth/verify-email/resend",
		"/auth/webauthn/login/options",
		"/auth/webauthn/login/verify",
		"/airports/search",
		// Legal documents are read before signing up.
		"/legal",
		"/legal/:documentType",
		"/legal/:documentType/changes",
		// Unauthenticated instructor signing links; a gin route *pattern*
		// matched via c.FullPath(), unlike the literal paths above.
		"/sign/:token",
	}, a.authService.AccessTokenState))

	// Throttled users.last_active_at stamp for authenticated requests.
	api.Use(middleware.RecordActivity(a.authService.RecordActivity))

	if os.Getenv("DISABLE_RATE_LIMIT") != "true" {
		applyRateLimits(api)
	}

	if a.legalService != nil {
		api.Use(middleware.RequireLegalAcceptance(a.legalService.AcceptanceRequired))
	}

	// Idempotent writes; a no-op for requests without an Idempotency-Key
	// header.
	a.idempotencyService = service.NewIdempotencyService(
		postgres.NewIdempotencyRepository(db),
		envDuration("IDEMPOTENCY_TTL", service.DefaultIdempotencyTTL),
		envDuration("IDEMPOTENCY_LEASE", service.DefaultIdempotencyLease),
		envIntNarrow("IDEMPOTENCY_MAX_RESPONSE_BYTES", service.DefaultIdempotencyMaxResponseBytes),
	)
	api.Use(middleware.IdempotencyMiddleware(a.idempotencyService))

	// Deletion tombstones. The rows are written by database triggers
	// (migration 000054); this serves and sweeps them.
	a.deletionService = service.NewDeletionService(
		postgres.NewDeletionRepository(db),
		envDuration("TOMBSTONE_RETENTION", service.DefaultTombstoneRetention),
	)
	a.apiHandler.SetDeletionService(a.deletionService)
	a.apiHandler.SetEmailDeliveryService(a.emailDeliveryService)

	// Unverified-account lifecycle. Constructed only when
	// UnverifiedCleanupDisabledReason returns empty; a non-empty reason means
	// neither the worker nor the admin endpoint exists.
	if reason := service.UnverifiedCleanupDisabledReason(a.emailSender.IsConfigured(), a.oidcService != nil); reason == "" {
		a.unverifiedAccountService = service.NewUnverifiedAccountService(
			a.userRepo,
			a.authService,
			a.emailSender,
			handlers.FrontendBaseURL,
			service.LoadUnverifiedAccountConfig(),
		)
		a.apiHandler.SetUnverifiedAccountService(a.unverifiedAccountService)
	} else {
		slog.Info("Unverified account cleanup disabled", "reason", reason)
	}

	generated.RegisterHandlersWithOptions(api, a.apiHandler, generated.GinServerOptions{
		ErrorHandler: func(c *gin.Context, err error, statusCode int) {
			// Sanitize generated wrapper errors — never expose raw error messages
			c.JSON(statusCode, gin.H{"error": "Invalid request parameters"})
		},
	})

	slog.Info("Routes registered from OpenAPI specification")
}
