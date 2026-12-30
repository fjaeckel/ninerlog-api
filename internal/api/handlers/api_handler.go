package handlers

import (
	"errors"
	"net/http"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/errcode"
	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/fjaeckel/ninerlog-api/internal/service/cloudbackup"
	"github.com/fjaeckel/ninerlog-api/internal/service/currency"
	"github.com/fjaeckel/ninerlog-api/internal/service/customreport"
	"github.com/fjaeckel/ninerlog-api/internal/updatecheck"
	"github.com/fjaeckel/ninerlog-api/pkg/email"
	"github.com/fjaeckel/ninerlog-api/pkg/jwt"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// APIHandler implements the generated.ServerInterface from OpenAPI spec
type APIHandler struct {
	authService            *service.AuthService
	licenseService         *service.LicenseService
	flightService          *service.FlightService
	flightSessionService   *service.FlightSessionService
	flightSignatureService *service.FlightSignatureService
	logbookService         *service.LogbookService
	credentialService      *service.CredentialService
	aircraftService        *service.AircraftService
	notificationService    *service.NotificationService
	twoFactorService       *service.TwoFactorService
	contactService         *service.ContactService
	classRatingService     *service.ClassRatingService
	currencyService        *currency.Service
	webauthnService        *service.WebAuthnService
	// oidcService is nil unless OIDC_ISSUER is configured. Non-nil means the
	// server runs in OIDC mode, which also switches every local credential
	// path off — see requireLocalAuth.
	oidcService *service.OIDCService
	// registrationDisabled is set by SetRegistrationEnabled(false); the zero
	// value accepts registrations.
	registrationDisabled bool
	jwtManager           *jwt.Manager
	flightCrewRepo       repository.FlightCrewRepository
	// Repositories used directly by the admin console, reports/analytics,
	// import history, announcements and bulk wipes.
	adminRepo        repository.AdminRepository
	announcementRepo repository.AnnouncementRepository
	flightImportRepo repository.FlightImportRepository
	reportsRepo      repository.ReportsRepository
	userDataService  *service.UserDataService
	restorer         *cloudbackup.Restorer
	adminRoles       *service.AdminRoleService
	emailSender      *email.Sender
	startedAt        time.Time
	corsOrigins      []string
	backupService    *cloudbackup.Service
	deletionService  *service.DeletionService
	// documentFileService is nil only if the subsystem was never wired up;
	// the operator-facing off switch lives inside the service itself.
	documentFileService *service.DocumentFileService
	// emailDeliveryService and unverifiedAccountService are nil until wired in
	// cmd/api/main.go; the admin endpoints that use them answer 503 when nil.
	emailDeliveryService     *service.EmailDeliveryService
	unverifiedAccountService *service.UnverifiedAccountService
	// updateChecker is nil until wired in cmd/api/main.go; GET /admin/update
	// then reports the check as disabled.
	updateChecker *updatecheck.Checker
	// customCurrencyService is wired in cmd/api/main.go via
	// SetCustomCurrencyService.
	customCurrencyService *currency.CustomService
	// customReportService is wired in cmd/api/main.go via
	// SetCustomReportService.
	customReportService *customreport.Service
	// licencePrivilegeService is wired in cmd/api/main.go via
	// SetLicencePrivilegeService.
	licencePrivilegeService *service.LicencePrivilegeService
	// legalService is wired in cmd/api via SetLegalService; nil publishes no
	// legal documents.
	legalService *service.LegalService
}

// NewAPIHandler creates a new unified API handler that implements the OpenAPI ServerInterface
func NewAPIHandler(
	authService *service.AuthService,
	licenseService *service.LicenseService,
	flightService *service.FlightService,
	credentialService *service.CredentialService,
	aircraftService *service.AircraftService,
	notificationService *service.NotificationService,
	twoFactorService *service.TwoFactorService,
	contactService *service.ContactService,
	classRatingService *service.ClassRatingService,
	currencyService *currency.Service,
	webauthnService *service.WebAuthnService,
	jwtManager *jwt.Manager,
	flightCrewRepo repository.FlightCrewRepository,
	adminRoles *service.AdminRoleService,
) *APIHandler {
	return &APIHandler{
		authService:         authService,
		licenseService:      licenseService,
		flightService:       flightService,
		credentialService:   credentialService,
		aircraftService:     aircraftService,
		notificationService: notificationService,
		twoFactorService:    twoFactorService,
		contactService:      contactService,
		classRatingService:  classRatingService,
		currencyService:     currencyService,
		webauthnService:     webauthnService,
		jwtManager:          jwtManager,
		flightCrewRepo:      flightCrewRepo,
		adminRoles:          adminRoles,
	}
}

// getUserIDFromContext extracts and validates user ID from authenticated context
func (h *APIHandler) getUserIDFromContext(c *gin.Context) (uuid.UUID, error) {
	// First check if the auth middleware already set the user ID
	if userID, exists := c.Get("userID"); exists {
		if id, ok := userID.(uuid.UUID); ok {
			return id, nil
		}
	}

	// Fallback: parse from Authorization header directly (for routes not covered by middleware)
	authHeader := c.GetHeader("Authorization")
	if authHeader == "" || len(authHeader) < 8 {
		return uuid.Nil, jwt.ErrInvalidToken
	}

	tokenString := authHeader[7:] // Remove "Bearer " prefix
	claims, err := h.jwtManager.ValidateAccessToken(tokenString)
	if err != nil {
		return uuid.Nil, err
	}

	return claims.UserID, nil
}

// requireUserID returns the authenticated user ID, or sends a 401 and false.
func (h *APIHandler) requireUserID(c *gin.Context) (uuid.UUID, bool) {
	userID, err := h.getUserIDFromContext(c)
	if err != nil {
		h.sendError(c, http.StatusUnauthorized, "Unauthorized")
		return uuid.Nil, false
	}
	return userID, true
}

// sendNotFoundOr500 sends 404 with notFound if err matches one of missing,
// else 500 with fallback.
func (h *APIHandler) sendNotFoundOr500(c *gin.Context, err error, notFound, fallback string, missing ...error) {
	for _, target := range missing {
		if errors.Is(err, target) {
			h.sendError(c, http.StatusNotFound, notFound)
			return
		}
	}
	h.sendError(c, http.StatusInternalServerError, fallback)
}

// nonNil returns s, or an empty slice if s is nil.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// getUserNameFromContext returns the authenticated user's display name, or ""
// if the user cannot be resolved; flightcalc treats an empty name as "any
// Instructor → Dual received".
func (h *APIHandler) getUserNameFromContext(c *gin.Context) string {
	userID, err := h.getUserIDFromContext(c)
	if err != nil || h.authService == nil {
		return ""
	}
	user, err := h.authService.GetUserByID(c.Request.Context(), userID)
	if err != nil || user == nil {
		return ""
	}
	return user.Name
}

// sendError sends a standardized error response matching OpenAPI Error schema.
//
// A 401 sent through here is a session refusal and carries
// errcode.SessionInvalid, which tells clients to refresh and replay. A 401
// that refuses a credential presented in the request (a password, passkey,
// sign-in code…) must go through sendCodedError with its own code instead, or
// a client would sign the user out over a mistyped password.
func (h *APIHandler) sendError(c *gin.Context, statusCode int, message string, details ...map[string]string) {
	code := ""
	if statusCode == http.StatusUnauthorized {
		code = errcode.SessionInvalid
	}
	h.sendCodedError(c, statusCode, code, message, details...)
}

// sendCodedError is sendError with an explicit machine-readable code (one of
// the errcode constants); an empty code omits the field.
func (h *APIHandler) sendCodedError(c *gin.Context, statusCode int, code, message string, details ...map[string]string) {
	errorResponse := generated.Error{
		Error: message,
	}
	if code != "" {
		errorResponse.Code = &code
	}

	if len(details) > 0 {
		errorDetails := make([]struct {
			Field   *string `json:"field,omitempty"`
			Message *string `json:"message,omitempty"`
		}, 0, len(details))

		for _, detail := range details {
			field := detail["field"]
			msg := detail["message"]
			errorDetails = append(errorDetails, struct {
				Field   *string `json:"field,omitempty"`
				Message *string `json:"message,omitempty"`
			}{
				Field:   &field,
				Message: &msg,
			})
		}
		errorResponse.Details = &errorDetails
	}

	c.JSON(statusCode, errorResponse)
}

// Verify that APIHandler implements the generated.ServerInterface
var _ generated.ServerInterface = (*APIHandler)(nil)

// isAdminUser reports whether the user is an admin; see service.IsAdmin.
func (h *APIHandler) isAdminUser(user *models.User) bool {
	return h.adminRoles.IsAdmin(user)
}

// buildUserResponse creates a generated.User from a models.User, including isAdmin
func (h *APIHandler) buildUserResponse(user *models.User) generated.User {
	twoFA := user.TwoFactorEnabled
	emailVerified := user.EmailVerified
	isAdmin := h.isAdminUser(user)
	method := generated.FlightTimeMethod(models.EffectiveFlightTimeMethod(user.DefaultFlightTimeMethod))
	tdf := generated.UserTimeDisplayFormat(user.TimeDisplayFormat)
	locale := generated.UserPreferredLocale(user.PreferredLocale)
	df := generated.UserDateFormat(user.DateFormat)
	clockFormat := user.ClockFormat
	if clockFormat == "" {
		clockFormat = models.ClockFormat24h
	}
	cf := generated.UserClockFormat(clockFormat)
	logbookTerms := user.LogbookTerms
	if logbookTerms == "" {
		logbookTerms = models.LogbookTermsLocalized
	}
	lt := generated.UserLogbookTerms(logbookTerms)
	ds := generated.UserDecimalSeparator(user.DecimalSeparator)
	recencyPerModel := user.RecencyPerModel
	recencyPerRegistration := user.RecencyPerRegistration
	columnMode := generated.UserFlightListColumnMode(models.NormalizeFlightListColumnMode(user.FlightListColumnMode))
	// Always an array, never null.
	columns := make([]generated.FlightListColumn, 0, len(user.FlightListColumns))
	for _, c := range user.FlightListColumns {
		columns = append(columns, generated.FlightListColumn(c))
	}
	return generated.User{
		Id:                      openapi_types.UUID(user.ID),
		Email:                   openapi_types.Email(user.Email),
		Name:                    user.Name,
		EmailVerified:           &emailVerified,
		TwoFactorEnabled:        &twoFA,
		IsAdmin:                 &isAdmin,
		TimeDisplayFormat:       &tdf,
		DefaultFlightTimeMethod: &method,
		DateFormat:              &df,
		ClockFormat:             &cf,
		LogbookTerms:            &lt,
		DecimalSeparator:        &ds,
		PreferredLocale:         &locale,
		RecencyPerModel:         &recencyPerModel,
		RecencyPerRegistration:  &recencyPerRegistration,
		FlightListColumnMode:    &columnMode,
		FlightListColumns:       &columns,
		HomeAirport:             user.HomeAirport,
		CreatedAt:               user.CreatedAt,
		UpdatedAt:               user.UpdatedAt,
	}
}
