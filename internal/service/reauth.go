package service

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/pkg/hash"
	"github.com/google/uuid"
)

// ErrReauthLocked is returned while password confirmation is locked after too
// many wrong passwords. Signing in is unaffected.
var ErrReauthLocked = errors.New("password confirmation is temporarily locked")

const (
	maxFailedReauthAttempts = 5
	reauthLockDuration      = 15 * time.Minute
)

// confirmPassword checks the password a signed-in user entered to confirm a
// sensitive change. Each attempt is counted before it is checked, on a counter
// separate from the login lockout; a correct password clears it. Returns
// ErrPasswordNotSet, ErrReauthLocked or ErrInvalidCredentials.
func confirmPassword(ctx context.Context, repo repository.UserRepository, user *models.User, password string) error {
	if !user.HasPassword() {
		return ErrPasswordNotSet
	}

	now := time.Now()
	claimed, err := repo.ClaimReauthAttempt(ctx, user.ID, now, maxFailedReauthAttempts, now.Add(reauthLockDuration))
	if err != nil {
		return err
	}
	if !claimed {
		ReauthAttemptsTotal.WithLabelValues("locked").Inc()
		return ErrReauthLocked
	}

	if err := hash.ComparePassword(user.PasswordHash, password); err != nil {
		ReauthAttemptsTotal.WithLabelValues("invalid_password").Inc()
		return ErrInvalidCredentials
	}

	if err := repo.ResetReauthAttempts(ctx, user.ID); err != nil {
		slog.Warn("failed to reset reauth attempts", "user_id", user.ID, "error", err)
	}
	ReauthAttemptsTotal.WithLabelValues("success").Inc()
	return nil
}

// ConfirmIdentity checks the current password and, for an account with 2FA
// enabled, a TOTP or recovery code. Returns the errors of confirmPassword,
// ErrTwoFactorRequired, ErrTwoFactorUnavailable, ErrInvalidTOTPCode or
// ErrAccountLocked.
func (s *AuthService) ConfirmIdentity(ctx context.Context, userID uuid.UUID, password, twoFactorCode string) error {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return err
	}
	if err := confirmPassword(ctx, s.userRepo, user, password); err != nil {
		return err
	}
	return s.checkSecondFactor(ctx, user, twoFactorCode)
}

// checkSecondFactor validates a TOTP or recovery code for an account with 2FA
// enabled and does nothing for any other account.
func (s *AuthService) checkSecondFactor(ctx context.Context, user *models.User, code string) error {
	if !user.TwoFactorEnabled {
		return nil
	}
	if strings.TrimSpace(code) == "" {
		return ErrTwoFactorRequired
	}
	if s.twoFactor == nil {
		return ErrTwoFactorUnavailable
	}
	valid, err := s.twoFactor.ValidateTOTP(ctx, user.ID, code)
	if err != nil {
		return err
	}
	if !valid {
		return ErrInvalidTOTPCode
	}
	return nil
}
