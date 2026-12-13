package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/airports"
	"github.com/fjaeckel/ninerlog-api/internal/api/middleware"
	"github.com/fjaeckel/ninerlog-api/internal/logging"
	"github.com/gin-gonic/gin"
)

const (
	// maxBackupBodyBytes caps the body of a backup restore.
	maxBackupBodyBytes = 200 << 20
	// restoreStatementTimeout is the statement timeout inside a restore
	// transaction.
	restoreStatementTimeout = 4 * time.Minute
)

func main() {
	logging.Setup()
	slog.Info("Starting NinerLog API...")

	cfg := loadConfig()

	db := openDatabase(cfg.dbURL)
	defer func() { _ = db.Close() }()
	runMigrations(db)

	// Load the in-memory airport database (OurAirports + mwgg, merged);
	// a failure here is non-fatal.
	airports.Init()

	a := wireServices(cfg, db)

	router := newRouter(cfg, db, a)
	startPprofServer()
	registerAPI(router, db, a)

	workerCtx, cancelWorkers := context.WithCancel(context.Background())
	defer cancelWorkers()
	startWorkers(workerCtx, a)

	serve(router, cfg.port, a.backupScheduler)
}

// applyRateLimits installs the per-path rate limiters on the /api/v1 group.
func applyRateLimits(api *gin.RouterGroup) {
	// Coarse global limiter on every authenticated route, keyed by user ID.
	generalRateLimit := middleware.NewUserRateLimitMiddleware("general", 120, 1*time.Minute)
	api.Use(generalRateLimit)

	// Tighter limits for expensive endpoints, layered on the general
	// limiter.
	expensiveRateLimit := middleware.NewUserRateLimitMiddleware("expensive", 15, 1*time.Minute)
	api.Use(middleware.RateLimitByPath(expensiveRateLimit,
		"/exports/pdf",
		"/exports/json",
		"/custom-currency/preview",
		"/reports/custom/preview",
		"/export", // /reports/custom/{reportId}/export
	))
	// Backup export and restore share the expensive bucket; the wipe
	// (DELETE) stays on the general limiter.
	api.Use(middleware.RateLimitByPathSegmentForMethods(expensiveRateLimit,
		[]string{http.MethodGet, http.MethodPost}, "/users/me/data"))
	// GET /imports/templates is exempt: it serves a static catalogue and is
	// read every time the import screen opens, so it must not spend the
	// budget reserved for actual imports.
	api.Use(middleware.RateLimitByPathPrefixExcept(expensiveRateLimit,
		[]string{"/imports/templates"}, "/imports"))

	// Advanced search ("q") gets its own per-user bucket, tunable via
	// SEARCH_RATE_LIMIT_PER_MINUTE; plain /flights listing stays under
	// the general limiter only.
	searchRateLimit := middleware.NewUserRateLimitMiddleware(
		"search", envInt("SEARCH_RATE_LIMIT_PER_MINUTE", 60), 1*time.Minute)
	api.Use(middleware.RateLimitByPathWithQueryParam(searchRateLimit, "/flights", "q"))

	authRateLimit := middleware.NewRateLimitMiddleware("auth", 10, 1*time.Minute)
	api.Use(middleware.RateLimitByPath(authRateLimit,
		"/auth/register",
		"/auth/login",
		"/auth/refresh",
		"/auth/logout",
		"/auth/2fa/login",
		"/auth/password-reset-request",
		"/auth/password-reset",
		"/auth/verify-email",
		"/auth/verify-email/resend",
		"/auth/webauthn/login/options",
		"/auth/webauthn/login/verify",
	))

	// OIDC login and the capability probe get their own budget.
	oidcRateLimit := middleware.NewRateLimitMiddleware("oidc", 60, 1*time.Minute)
	api.Use(middleware.RateLimitByPath(oidcRateLimit,
		"/auth/providers",
		"/auth/oidc/authorize",
		"/auth/oidc/callback",
		"/auth/oidc/exchange",
	))

	// Admin endpoints: 30 requests per minute per IP.
	adminRateLimit := middleware.NewRateLimitMiddleware("admin", 30, 1*time.Minute)
	api.Use(middleware.RateLimitByPath(adminRateLimit,
		"/admin/stats",
		"/admin/users",
		"/admin/audit-log",
		"/admin/maintenance/cleanup-tokens",
		"/admin/maintenance/smtp-test",
		"/admin/announcements",
		"/admin/config",
		"/disable",
		"/enable",
		"/unlock",
		"/reset-2fa",
	))

	// Public signing links, rate-limited by path prefix.
	signRateLimit := middleware.NewRateLimitMiddleware("sign", 20, 1*time.Minute)
	api.Use(middleware.RateLimitByPathPrefix(signRateLimit, "/sign/"))

	// Licence/credential files: uploads share the "expensive" budget;
	// reads get their own per-user bucket, tunable via
	// FILE_READ_RATE_LIMIT_PER_MINUTE.
	fileReadRateLimit := middleware.NewUserRateLimitMiddleware(
		"file_read", envInt("FILE_READ_RATE_LIMIT_PER_MINUTE", 90), 1*time.Minute)
	api.Use(middleware.RateLimitByPathSegmentForMethods(
		fileReadRateLimit, []string{http.MethodGet}, "/files"))
	api.Use(middleware.RateLimitByPathSegmentForMethods(
		expensiveRateLimit, []string{http.MethodPost, http.MethodDelete}, "/files"))

	// Authenticated signature actions that trigger outbound email.
	signatureEmailRateLimit := middleware.NewRateLimitMiddleware("signature_email", 10, 1*time.Minute)
	api.Use(middleware.RateLimitByPath(signatureEmailRateLimit,
		"/signatures",
		"/resend",
	))
}
