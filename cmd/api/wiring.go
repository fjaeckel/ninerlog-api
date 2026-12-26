package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/handlers"
	"github.com/fjaeckel/ninerlog-api/internal/legal"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/internal/repository/postgres"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/fjaeckel/ninerlog-api/internal/service/cloudbackup"
	"github.com/fjaeckel/ninerlog-api/internal/service/cloudbackup/provider"
	"github.com/fjaeckel/ninerlog-api/internal/service/cloudbackup/provider/s3"
	"github.com/fjaeckel/ninerlog-api/internal/service/cloudbackup/provider/sftp"
	"github.com/fjaeckel/ninerlog-api/internal/service/cloudbackup/provider/webdav"
	"github.com/fjaeckel/ninerlog-api/internal/service/currency"
	"github.com/fjaeckel/ninerlog-api/internal/service/customreport"
	"github.com/fjaeckel/ninerlog-api/internal/updatecheck"
	"github.com/fjaeckel/ninerlog-api/pkg/cryptoutil"
	"github.com/fjaeckel/ninerlog-api/pkg/email"
	"github.com/fjaeckel/ninerlog-api/pkg/jwt"
	"github.com/google/uuid"
)

// app holds the wired services that the router, the background workers and
// the server lifecycle use.
type app struct {
	apiHandler           *handlers.APIHandler
	jwtManager           *jwt.Manager
	userRepo             *postgres.UserRepository
	authService          *service.AuthService
	notificationService  *service.NotificationService
	emailSender          *email.Sender
	emailDeliveryService *service.EmailDeliveryService
	retentionService     *service.RetentionService
	oidcService          *service.OIDCService
	webauthnService      *service.WebAuthnService
	legalService         *service.LegalService
	updateChecker        *updatecheck.Checker
	backupScheduler      *cloudbackup.Scheduler
	startedAt            time.Time

	// Set by registerAPI.
	idempotencyService       *service.IdempotencyService
	deletionService          *service.DeletionService
	unverifiedAccountService *service.UnverifiedAccountService
}

// wireServices constructs the repositories, services and the aggregate API
// handler, including the optional OIDC, WebAuthn and cloud backup subsystems.
func wireServices(cfg config, db *sql.DB) *app {
	jwtManager := jwt.NewManager(cfg.jwtSecret, cfg.refreshSecret, 15*time.Minute, 7*24*time.Hour)

	userRepo := postgres.NewUserRepository(db)
	refreshTokenRepo := postgres.NewRefreshTokenRepository(db)
	passwordResetRepo := postgres.NewPasswordResetTokenRepository(db)
	emailVerificationRepo := postgres.NewEmailVerificationTokenRepository(db)
	licenseRepo := postgres.NewLicenseRepository(db)
	flightRepo := postgres.NewFlightRepository(db)
	flightBaselineRepo := postgres.NewFlightBaselineRepository(db)
	totpAEAD := loadTOTPKey(oidcModeConfigured())

	twoFactorService := service.NewTwoFactorService(userRepo, jwtManager, totpAEAD)
	twoFactorService.SetSecretStore(postgres.NewTwoFactorSecretRepository(db))
	requireReadableTOTPSecrets(twoFactorService, oidcModeConfigured())
	encryptPlaintextTOTPSecrets(twoFactorService)
	sessionPolicy := loadSessionPolicy()
	authService := service.NewAuthService(userRepo, refreshTokenRepo, passwordResetRepo, emailVerificationRepo, jwtManager, twoFactorService, sessionPolicy)
	licenseService := service.NewLicenseService(licenseRepo)
	flightService := service.NewFlightService(flightRepo, flightBaselineRepo)
	flightSessionRepo := postgres.NewFlightSessionRepository(db)
	credentialRepo := postgres.NewCredentialRepository(db)
	credentialService := service.NewCredentialService(credentialRepo)
	aircraftRepo := postgres.NewAircraftRepository(db)
	aircraftService := service.NewAircraftService(aircraftRepo)
	notifRepo := postgres.NewNotificationRepository(db)
	smtpConfig := email.LoadSMTPConfig()
	emailSender := email.NewSender(smtpConfig)

	// The delivery recorder is attached after construction.
	emailDeliveryService := service.NewEmailDeliveryService(postgres.NewEmailDeliveryRepository(db))
	emailSender.SetDeliveryRecorder(emailDeliveryService)
	emailDeliveryService.RefreshSuppressionGauge(context.Background())

	contactRepo := postgres.NewContactRepository(db)
	contactService := service.NewContactService(contactRepo)
	classRatingRepo := postgres.NewClassRatingRepository(db)
	classRatingService := service.NewClassRatingService(classRatingRepo, licenseRepo)
	flightCrewRepo := postgres.NewFlightCrewRepository(db)
	webauthnCredRepo := postgres.NewWebAuthnCredentialRepository(db)
	webauthnSessionRepo := postgres.NewWebAuthnSessionRepository(db)

	flightDataProvider := postgres.NewCurrencyFlightDataProvider(db)
	currencyService := currency.NewService(newCurrencyRegistry(), licenseRepo, classRatingRepo, flightDataProvider)
	licencePrivilegeRepo := postgres.NewLicencePrivilegeRepository(db)
	currencyService.SetPrivilegeSource(licencePrivilegeRepo)
	licencePrivilegeService := service.NewLicencePrivilegeService(licencePrivilegeRepo, licenseRepo)

	// Custom (user-authored) currency rules
	customCurrencyRepo := postgres.NewCustomCurrencyRuleRepository(db)
	customCurrencyEvaluator := currency.NewCustomEvaluator(postgres.NewCustomCurrencyDataProvider(db))
	customCurrencyService := currency.NewCustomService(customCurrencyRepo, customCurrencyEvaluator)

	notificationService := service.NewNotificationService(notifRepo, credentialRepo, flightRepo, licenseRepo, userRepo, emailSender, currencyService, customCurrencyService)

	oidcService := newOIDCService(db, userRepo, authService)
	webauthnService := newWebAuthnService(cfg.corsOrigin, oidcService != nil,
		webauthnCredRepo, webauthnSessionRepo, userRepo, authService)

	adminRepo := postgres.NewAdminRepository(db)
	adminRoleService := service.NewAdminRoleService(adminRepo, cfg.adminEmail)
	logbookRepo := postgres.NewLogbookRepository(db)
	flightSignatureRepo := postgres.NewFlightSignatureRepository(db)
	logbookService := service.NewLogbookService(logbookRepo, licenseRepo, flightRepo, flightSignatureRepo)
	flightService.SetLogbookService(logbookService)

	apiHandler := handlers.NewAPIHandler(authService, licenseService, flightService, credentialService, aircraftService, notificationService, twoFactorService, contactService, classRatingService, currencyService, webauthnService, jwtManager, flightCrewRepo, adminRoleService)
	apiHandler.SetLogbookService(logbookService)
	apiHandler.SetOIDCService(oidcService)
	// REGISTRATION_ENABLED=false closes self-service sign-up; existing accounts
	// are unaffected.
	registrationEnabled := envBool("REGISTRATION_ENABLED", true)
	apiHandler.SetRegistrationEnabled(registrationEnabled)
	if !registrationEnabled && oidcService == nil {
		slog.Info("Self-service registration disabled (REGISTRATION_ENABLED=false)")
	}
	apiHandler.SetCustomCurrencyService(customCurrencyService)
	apiHandler.SetLicencePrivilegeService(licencePrivilegeService)
	apiHandler.SetCustomReportService(customreport.NewService(
		postgres.NewCustomReportRepository(db),
		service.NewLogbookScope(classRatingService, aircraftService),
	))
	// Repositories the handler uses directly (admin console, reports, import
	// history, announcements, bulk wipes) — no raw *sql.DB reaches a handler.
	apiHandler.SetAdminRepository(adminRepo)
	if id, err := adminRoleService.PromoteBootstrap(context.Background()); err != nil {
		slog.Error("Failed to promote ADMIN_EMAIL account", "error", err)
	} else if id != uuid.Nil {
		slog.Info("Promoted ADMIN_EMAIL account to admin", "user_id", id)
	}
	apiHandler.SetAnnouncementRepository(postgres.NewAnnouncementRepository(db))
	apiHandler.SetFlightImportRepository(postgres.NewFlightImportRepository(db))
	apiHandler.SetReportsRepository(postgres.NewReportsRepository(db))
	apiHandler.SetUserContentRepository(postgres.NewUserContentRepository(db))
	restorer := cloudbackup.NewRestorer(postgres.NewRestoreStore(db, restoreStatementTimeout))
	restorer.SetLogbookService(logbookService)
	apiHandler.SetRestorer(restorer)
	apiHandler.SetEmailSender(emailSender)
	flightSessionService := service.NewFlightSessionService(flightSessionRepo, aircraftRepo, flightService)
	apiHandler.SetFlightSessionService(flightSessionService)
	flightSignatureService := service.NewFlightSignatureService(flightSignatureRepo, flightRepo, userRepo)
	flightSignatureService.SetCrewRepository(flightCrewRepo)
	apiHandler.SetFlightSignatureService(flightSignatureService)
	// Licence/credential reference files (JPEG, PNG, PDF).
	// DOCUMENT_FILES_ENABLED=false turns the feature off: every /files
	// endpoint answers 403, GET /features reports it, stored rows are kept.
	// DOCUMENT_IMAGES_ENABLED is the legacy name for the same knob.
	documentFilesEnabled := envBoolWithLegacy("DOCUMENT_FILES_ENABLED", "DOCUMENT_IMAGES_ENABLED", true)
	documentFileService := service.NewDocumentFileService(
		postgres.NewDocumentFileRepository(db), licenseRepo, credentialRepo, documentFilesEnabled)
	apiHandler.SetDocumentFileService(documentFileService)

	legalService := newLegalService(db)
	apiHandler.SetLegalService(legalService)

	startedAt := time.Now()
	apiHandler.SetStartedAt(startedAt)
	apiHandler.SetCORSOrigins(cfg.corsOrigins)

	// Release check against GitHub (UPDATE_CHECK_ENABLED=false opts out).
	updateChecker := updatecheck.New(updatecheck.FromEnv())
	apiHandler.SetUpdateChecker(updateChecker)

	return &app{
		apiHandler:           apiHandler,
		jwtManager:           jwtManager,
		userRepo:             userRepo,
		authService:          authService,
		notificationService:  notificationService,
		emailSender:          emailSender,
		emailDeliveryService: emailDeliveryService,
		retentionService:     service.NewRetentionService(postgres.NewRetentionRepository(db)),
		oidcService:          oidcService,
		webauthnService:      webauthnService,
		legalService:         legalService,
		updateChecker:        updateChecker,
		backupScheduler:      newBackupScheduler(db, apiHandler),
		startedAt:            startedAt,
	}
}

// newLegalService loads the documents under LEGAL_DOCS_PATH, or returns nil
// when it is unset or holds none. An unreadable or misnamed file is fatal.
func newLegalService(db *sql.DB) *service.LegalService {
	path := os.Getenv("LEGAL_DOCS_PATH")
	if path == "" {
		slog.Info("No legal documents published (set LEGAL_DOCS_PATH to require acceptance)")
		return nil
	}
	library, err := legal.Load(path)
	if err != nil {
		fatal("invalid LEGAL_DOCS_PATH", "error", err)
	}
	if library.Empty() {
		slog.Info("No legal documents published (LEGAL_DOCS_PATH holds none)", "path", path)
		return nil
	}
	legalService := service.NewLegalService(library, postgres.NewLegalAcceptanceRepository(db))
	for _, ref := range legalService.Current() {
		slog.Info("Legal document in effect", "document", ref.Type, "version", ref.Version)
	}
	return legalService
}

// loadTOTPKey returns the AEAD for TOTP secrets at rest; see totpKeyFromEnv.
// A refusal is fatal.
func loadTOTPKey(oidcMode bool) *cryptoutil.AEAD {
	aead, err := totpKeyFromEnv(oidcMode)
	if err != nil {
		fatal(err.Error())
	}
	switch {
	case aead != nil:
		slog.Info("TOTP secrets encrypted at rest")
	case !oidcMode:
		slog.Warn("TOTP_ENCRYPTION_KEY not set and TOTP_ALLOW_PLAINTEXT=true — 2FA secrets are stored unencrypted")
	}
	return aead
}

// totpKeyFromEnv reads TOTP_ENCRYPTION_KEY (base64, 32 bytes). Without a key
// it returns nil in OIDC mode or when TOTP_ALLOW_PLAINTEXT is exactly "true",
// and an error otherwise. A malformed key is an error.
func totpKeyFromEnv(oidcMode bool) (*cryptoutil.AEAD, error) {
	totpKey := os.Getenv("TOTP_ENCRYPTION_KEY")
	if totpKey == "" {
		if oidcMode || os.Getenv("TOTP_ALLOW_PLAINTEXT") == "true" {
			return nil, nil
		}
		return nil, errors.New("TOTP_ENCRYPTION_KEY is not set: generate one with `openssl rand -base64 32`, " +
			"or set TOTP_ALLOW_PLAINTEXT=true to store 2FA secrets unencrypted")
	}
	aead, err := cryptoutil.NewFromBase64(totpKey)
	if err != nil {
		return nil, fmt.Errorf("invalid TOTP_ENCRYPTION_KEY: %w", err)
	}
	return aead, nil
}

// oidcModeConfigured reports whether OIDC_ISSUER selects OIDC mode. A
// malformed OIDC configuration is reported by newOIDCService.
func oidcModeConfigured() bool {
	cfg, err := service.LoadOIDCConfig()
	return err == nil && cfg.Enabled()
}

// requireReadableTOTPSecrets is fatal in local mode when stored secrets cannot
// be decrypted with the configured key, or their state cannot be read.
func requireReadableTOTPSecrets(twoFactor *service.TwoFactorService, oidcMode bool) {
	if oidcMode {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := twoFactor.CheckSecretsReadable(ctx); err != nil {
		fatal("refusing to start: stored TOTP secrets are unreadable", "error", err)
	}
}

// encryptPlaintextTOTPSecrets rewrites stored plaintext TOTP secrets in
// encrypted form. A failure is logged; the secrets stay readable.
func encryptPlaintextTOTPSecrets(twoFactor *service.TwoFactorService) {
	if !twoFactor.EncryptsSecrets() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	n, err := twoFactor.EncryptPlaintextSecrets(ctx)
	if err != nil {
		slog.Error("failed to encrypt stored TOTP secrets", "encrypted", n, "error", err)
		return
	}
	if n > 0 {
		slog.Info("encrypted stored TOTP secrets", "count", n)
	}
}

// loadSessionPolicy reads MAX_SESSIONS_PER_USER and REFRESH_REUSE_GRACE.
func loadSessionPolicy() service.SessionPolicy {
	sessionPolicy := service.SessionPolicy{
		MaxPerUser: envIntNarrow("MAX_SESSIONS_PER_USER", service.DefaultMaxSessionsPerUser),
		ReuseGrace: envDuration("REFRESH_REUSE_GRACE", service.DefaultRefreshReuseGrace),
	}
	slog.Info("Session policy configured",
		"max_per_user", sessionPolicy.MaxPerUser, "reuse_grace", sessionPolicy.ReuseGrace.String())
	return sessionPolicy
}

// newCurrencyRegistry registers the EASA, FAA, Other and German UL evaluators.
func newCurrencyRegistry() *currency.Registry {
	registry := currency.NewRegistry()
	registry.Register(currency.NewEASAEvaluator())
	registry.Register(currency.NewFAAEvaluator())
	registry.Register(currency.NewOtherEvaluator())
	ulEval := currency.NewGermanULEvaluator()
	registry.RegisterMulti(ulEval, ulEval.Authorities()...)
	return registry
}

// newOIDCService returns the OIDC single sign-on service when OIDC_ISSUER is
// set, or nil in local authentication mode. When enabled, every local
// credential path (passwords, registration, email verification, TOTP,
// passkeys) is switched off. A malformed configuration is fatal.
func newOIDCService(db *sql.DB, userRepo *postgres.UserRepository, authService *service.AuthService) *service.OIDCService {
	oidcConfig, err := service.LoadOIDCConfig()
	if err != nil {
		fatal("invalid OIDC configuration", "error", err)
	}
	if !oidcConfig.Enabled() {
		slog.Info("Local authentication mode (set OIDC_ISSUER to use single sign-on)")
		return nil
	}
	oidcIdentityRepo := postgres.NewOIDCIdentityRepository(db)
	oidcService, err := service.NewOIDCService(oidcConfig, userRepo, oidcIdentityRepo, authService)
	if err != nil {
		fatal("failed to initialize OIDC", "error", err)
	}
	slog.Info("OIDC mode enabled — local passwords, registration, 2FA and passkeys are disabled",
		"issuer", oidcConfig.Issuer,
		"provider_name", oidcConfig.ProviderName,
		"scopes", strings.Join(oidcConfig.Scopes, " "),
		"link_by_verified_email", oidcConfig.LinkByVerifiedEmail,
		"trust_email_verified", oidcConfig.TrustEmailVerified)
	return oidcService
}

// newWebAuthnService returns the passkey service when WEBAUTHN_RP_ID is set
// and OIDC is off, or nil. WEBAUTHN_RP_ORIGINS defaults to corsOrigin.
func newWebAuthnService(
	corsOrigin string,
	oidcEnabled bool,
	credRepo repository.WebAuthnCredentialRepository,
	sessionRepo repository.WebAuthnSessionRepository,
	userRepo *postgres.UserRepository,
	authService *service.AuthService,
) *service.WebAuthnService {
	rpID := os.Getenv("WEBAUTHN_RP_ID")
	rpName := envOr("WEBAUTHN_RP_NAME", "NinerLog")
	origins := splitTrim(envOr("WEBAUTHN_RP_ORIGINS", corsOrigin))
	// TTL for stored ceremony state; also drives the client-side WebAuthn
	// timeout.
	sessionTTL := service.DefaultWebAuthnSessionTTL
	if raw := os.Getenv("WEBAUTHN_SESSION_TTL"); raw != "" {
		parsed, parseErr := time.ParseDuration(raw)
		if parseErr != nil || parsed <= 0 {
			slog.Warn("Ignoring invalid WEBAUTHN_SESSION_TTL, using default",
				"value", raw, "default", sessionTTL.String())
		} else {
			sessionTTL = parsed
		}
	}
	maxOpenCeremonies := envIntNarrow("WEBAUTHN_MAX_OPEN_CEREMONIES",
		service.DefaultWebAuthnMaxOpenCeremonies)

	switch {
	case oidcEnabled:
		slog.Info("WebAuthn disabled (OIDC mode owns authentication)")
	case rpID != "":
		svc, err := service.NewWebAuthnService(rpID, rpName, origins,
			credRepo, sessionRepo, userRepo, authService,
			sessionTTL, maxOpenCeremonies)
		if err != nil {
			slog.Warn("WebAuthn disabled", "error", err)
			return nil
		}
		slog.Info("WebAuthn enabled", "rp_id", rpID,
			"session_ttl", sessionTTL.String(),
			"max_open_ceremonies", maxOpenCeremonies)
		return svc
	default:
		slog.Info("WebAuthn disabled (set WEBAUTHN_RP_ID to enable)")
	}
	return nil
}

// newBackupScheduler wires the cloud backup service into apiHandler and
// returns its scheduler when BACKUP_CREDENTIALS_KEY is set, or nil. A bad key
// or a failed initialisation is fatal.
func newBackupScheduler(db *sql.DB, apiHandler *handlers.APIHandler) *cloudbackup.Scheduler {
	backupKey := os.Getenv("BACKUP_CREDENTIALS_KEY")
	if backupKey == "" {
		slog.Info("Cloud backups disabled (set BACKUP_CREDENTIALS_KEY to enable)")
		return nil
	}
	aead, err := cryptoutil.NewFromBase64(backupKey)
	if err != nil {
		fatal("invalid BACKUP_CREDENTIALS_KEY", "error", err)
	}
	registry := provider.NewRegistry()
	registry.Register(s3.New())
	registry.Register(sftp.New())
	registry.Register(webdav.New())
	// Same builder as GET /exports/json.
	backupSvc, err := cloudbackup.New(cloudbackup.Options{
		DestinationRepo: postgres.NewBackupDestinationRepository(db),
		RunRepo:         postgres.NewBackupRunRepository(db),
		Registry:        registry,
		Crypto:          aead,
		Builder:         apiHandler.BackupPayloadBuilder(),
	})
	if err != nil {
		fatal("failed to initialize cloud backup service", "error", err)
	}
	apiHandler.SetBackupService(backupSvc)
	scheduler := cloudbackup.NewScheduler(backupSvc, 0, nil)
	slog.Info("Cloud backups enabled (S3, SFTP, WebDAV providers)")
	return scheduler
}
