package handlers

import (
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/airports"
	"github.com/fjaeckel/ninerlog-api/internal/api/errcode"
	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/gin-gonic/gin"
)

// GetCurrentUser implements GET /users/me
// (GET /users/me)
func (h *APIHandler) GetCurrentUser(c *gin.Context) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}

	user, err := h.authService.GetUserByID(c.Request.Context(), userID)
	if err != nil {
		h.sendError(c, http.StatusNotFound, "User not found")
		return
	}

	c.JSON(http.StatusOK, h.buildUserResponse(user))
}

// UpdateCurrentUser implements PATCH /users/me
// (PATCH /users/me)
func (h *APIHandler) UpdateCurrentUser(c *gin.Context) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}

	var req generated.UpdateCurrentUserJSONRequestBody
	if err := c.ShouldBindJSON(&req); err != nil {
		h.sendError(c, http.StatusBadRequest, "Invalid request body")
		return
	}

	user, err := h.authService.GetUserByID(c.Request.Context(), userID)
	if err != nil {
		h.sendError(c, http.StatusNotFound, "User not found")
		return
	}

	// In OIDC mode the provider owns the identity fields.
	if h.OIDCEnabled() && (req.Name != nil || req.Email != nil) {
		h.sendError(c, http.StatusForbidden,
			"Name and email are managed by the identity provider and cannot be changed here")
		return
	}

	if req.Name != nil {
		user.Name = strings.TrimSpace(*req.Name)
	}

	// Changing the email address requires the current password; the new
	// address must be re-verified.
	emailChanged := false
	if req.Email != nil {
		newEmail := strings.ToLower(strings.TrimSpace(string(*req.Email)))
		if !strings.EqualFold(newEmail, user.Email) {
			if _, err := mail.ParseAddress(newEmail); err != nil {
				h.sendError(c, http.StatusBadRequest, "Invalid email address")
				return
			}
			if req.CurrentPassword == nil || *req.CurrentPassword == "" {
				h.sendError(c, http.StatusBadRequest, "currentPassword is required to change the email address")
				return
			}
			if err := h.authService.VerifyPassword(c.Request.Context(), userID, *req.CurrentPassword); err != nil {
				h.sendCodedError(c, http.StatusUnauthorized, errcode.InvalidCredentials, "Password is incorrect")
				return
			}
			changed, err := h.adminRoles.ChangeOwnEmail(c.Request.Context(), user, newEmail)
			switch {
			case errors.Is(err, service.ErrLastAdmin):
				h.sendError(c, http.StatusConflict,
					"You are the last admin: grant admin rights to another account before changing your email address")
				return
			case errors.Is(err, service.ErrUserAlreadyExists):
				h.sendError(c, http.StatusConflict, "This email is already in use by another account")
				return
			case err != nil:
				h.sendError(c, http.StatusInternalServerError, "Failed to update user")
				return
			}
			if !changed {
				user.Email = newEmail
				user.EmailVerified = false
			}
			emailChanged = true
		}
	}
	if req.DefaultFlightTimeMethod != nil {
		method := string(*req.DefaultFlightTimeMethod)
		if method != models.FlightTimeBlock && method != models.FlightTimeHobbs && method != models.FlightTimeManual {
			h.sendError(c, http.StatusBadRequest, models.ErrFlightTimeMethod.Error())
			return
		}
		user.DefaultFlightTimeMethod = method
	}
	if req.TimeDisplayFormat != nil {
		format := string(*req.TimeDisplayFormat)
		if format == "hm" || format == "decimal" {
			user.TimeDisplayFormat = format
		}
	}
	if req.DateFormat != nil {
		df := string(*req.DateFormat)
		if df == "DD.MM.YYYY" || df == "MM/DD/YYYY" || df == "YYYY-MM-DD" {
			user.DateFormat = df
		}
	}
	if req.ClockFormat != nil {
		cf := string(*req.ClockFormat)
		if cf == models.ClockFormat24h || cf == models.ClockFormat12h {
			user.ClockFormat = cf
		}
	}
	if req.LogbookTerms != nil {
		lt := string(*req.LogbookTerms)
		if lt == models.LogbookTermsLocalized || lt == models.LogbookTermsEnglish {
			user.LogbookTerms = lt
		}
	}
	if req.DecimalSeparator != nil {
		ds := string(*req.DecimalSeparator)
		if ds == "comma" || ds == "dot" {
			user.DecimalSeparator = ds
		}
	}
	if req.PreferredLocale != nil {
		locale := string(*req.PreferredLocale)
		if locale == "en" || locale == "de" {
			user.PreferredLocale = locale
		}
	}
	if req.HomeAirport != nil {
		home, err := normalizeHomeAirport(*req.HomeAirport)
		if err != nil {
			h.sendError(c, http.StatusBadRequest, "Unknown home airport code")
			return
		}
		user.HomeAirport = home
	}
	assignIfSet(&user.RecencyPerModel, req.RecencyPerModel)
	assignIfSet(&user.RecencyPerRegistration, req.RecencyPerRegistration)
	if req.FlightListColumnMode != nil {
		mode := string(*req.FlightListColumnMode)
		if mode == models.FlightListColumnModeAuto || mode == models.FlightListColumnModeCustom {
			user.FlightListColumnMode = mode
		}
	}
	// An empty array is meaningful: the list is replaced whenever present.
	if req.FlightListColumns != nil {
		columns := make([]string, 0, len(*req.FlightListColumns))
		for _, c := range *req.FlightListColumns {
			columns = append(columns, string(c))
		}
		user.FlightListColumns = models.NormalizeFlightListColumns(columns)
	}

	if err := h.authService.UpdateUser(c.Request.Context(), user); err != nil {
		if errors.Is(err, service.ErrUserAlreadyExists) {
			h.sendError(c, http.StatusConflict, "This email is already in use by another account")
			return
		}
		h.sendError(c, http.StatusInternalServerError, "Failed to update user")
		return
	}

	// Send a verification link to the new address. Failures are non-fatal.
	if emailChanged {
		if token, err := h.authService.CreateEmailVerificationToken(c.Request.Context(), userID); err == nil {
			h.sendVerificationEmail(c.Request.Context(), user.Email, user.Name, user.PreferredLocale, token)
		}
	}

	c.JSON(http.StatusOK, h.buildUserResponse(user))
}

// GetMyStatistics implements GET /users/me/statistics
func (h *APIHandler) GetMyStatistics(c *gin.Context, params generated.GetMyStatisticsParams) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}

	var startDate, endDate *time.Time
	if params.StartDate != nil {
		t := params.StartDate.Time
		startDate = &t
	}
	if params.EndDate != nil {
		t := params.EndDate.Time
		endDate = &t
	}

	stats, baseline, err := h.flightService.GetStatsByUserID(c.Request.Context(), userID, startDate, endDate, true)
	if err != nil {
		h.sendError(c, http.StatusInternalServerError, "Failed to calculate statistics")
		return
	}

	statistics := generated.Statistics{
		TotalFlights:        stats.TotalFlights,
		TotalMinutes:        stats.TotalMinutes,
		PicMinutes:          stats.PICMinutes,
		DualMinutes:         stats.DualMinutes,
		NightMinutes:        stats.NightMinutes,
		IfrMinutes:          stats.IFRMinutes,
		SoloMinutes:         ptrInt(stats.SoloMinutes),
		SicMinutes:          ptrInt(stats.SICMinutes),
		DualGivenMinutes:    ptrInt(stats.DualGivenMinutes),
		PicusMinutes:        ptrInt(stats.PICUSMinutes),
		SpicMinutes:         ptrInt(stats.SPICMinutes),
		ExaminerMinutes:     ptrInt(stats.ExaminerMinutes),
		ReliefMinutes:       ptrInt(stats.ReliefMinutes),
		CrossCountryMinutes: ptrInt(stats.CrossCountryMinutes),
		LandingsDay:         stats.LandingsDay,
		LandingsNight:       stats.LandingsNight,
	}
	if baseline != nil {
		statistics.Baseline = baselineContribution(baseline)
	}

	c.JSON(http.StatusOK, statistics)
}

// errUnknownHomeAirport is returned for a home airport code missing from the
// airport database.
var errUnknownHomeAirport = errors.New("unknown home airport code")

// maxHomeAirportLength is the home_airport column width.
const maxHomeAirportLength = 16

// normalizeHomeAirport returns the stored form of a requested home airport:
// nil for an empty code, otherwise the airport database identifier. Without a
// loaded airport database the code is kept as entered, upper-cased.
func normalizeHomeAirport(code string) (*string, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		return nil, nil
	}
	if len(code) > maxHomeAirportLength {
		return nil, errUnknownHomeAirport
	}
	if a := airports.LookupCode(code); a != nil {
		ident := a.ICAO
		return &ident, nil
	}
	if airports.Count() > 0 {
		return nil, errUnknownHomeAirport
	}
	return &code, nil
}
