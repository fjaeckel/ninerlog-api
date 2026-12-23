package handlers

import (
	"errors"
	"net/http"

	"github.com/fjaeckel/ninerlog-api/internal/api/errcode"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/gin-gonic/gin"
)

// sendReauthError answers a refused password or second-factor confirmation
// and reports whether err was one.
func (h *APIHandler) sendReauthError(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, service.ErrInvalidCredentials), errors.Is(err, service.ErrPasswordNotSet):
		h.sendCodedError(c, http.StatusUnauthorized, errcode.InvalidCredentials, "Password is incorrect")
	case errors.Is(err, service.ErrTwoFactorRequired):
		h.sendCodedError(c, http.StatusUnauthorized, errcode.TwoFactorRequired,
			"Enter a code from your authenticator app or one of your recovery codes.")
	case errors.Is(err, service.ErrInvalidTOTPCode):
		h.sendCodedError(c, http.StatusUnauthorized, errcode.InvalidTwoFactorCode, "Invalid two-factor code")
	case errors.Is(err, service.ErrReauthLocked), errors.Is(err, service.ErrAccountLocked):
		h.sendError(c, http.StatusTooManyRequests, "Too many failed attempts. Please try again in 15 minutes.")
	default:
		return false
	}
	return true
}
