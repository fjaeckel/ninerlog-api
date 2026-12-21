package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/fjaeckel/ninerlog-api/pkg/jwt"
	"github.com/pquerna/otp/totp"
)

// After enough wrong codes the account locks, and subsequent attempts are
// rejected with ErrAccountLocked even when the code is correct.
func TestValidateTOTP_LocksAfterRepeatedFailures(t *testing.T) {
	svc, repo := setup2FAService()
	ctx := context.Background()
	user := createTestUserFor2FA(repo)

	secret, _, err := svc.SetupTOTP(ctx, user.ID)
	if err != nil {
		t.Fatalf("SetupTOTP: %v", err)
	}
	code, _ := totp.GenerateCode(secret, time.Now())
	if _, err := svc.VerifyAndEnable(ctx, user.ID, code); err != nil {
		t.Fatalf("VerifyAndEnable: %v", err)
	}

	realCode, _ := totp.GenerateCode(secret, time.Now())
	wrong := "000000"
	if wrong == realCode {
		wrong = "111111"
	}

	// 5 failed attempts (maxFailedLoginAttempts) trip the lockout.
	for i := 0; i < 5; i++ {
		valid, err := svc.ValidateTOTP(ctx, user.ID, wrong)
		if valid {
			t.Fatalf("attempt %d: wrong code unexpectedly accepted", i+1)
		}
		if err != nil && !errors.Is(err, service.ErrAccountLocked) {
			t.Fatalf("attempt %d: unexpected error %v", i+1, err)
		}
	}

	// A correct code must now be refused because the account is locked.
	fresh, _ := totp.GenerateCode(secret, time.Now())
	valid, err := svc.ValidateTOTP(ctx, user.ID, fresh)
	if valid {
		t.Error("valid code accepted on a locked account")
	}
	if !errors.Is(err, service.ErrAccountLocked) {
		t.Errorf("expected ErrAccountLocked, got %v", err)
	}
}

// A successful validation before the threshold clears the failure counter.
func TestValidateTOTP_SuccessResetsFailureCounter(t *testing.T) {
	svc, repo := setup2FAService()
	ctx := context.Background()
	user := createTestUserFor2FA(repo)

	secret, _, _ := svc.SetupTOTP(ctx, user.ID)
	code, _ := totp.GenerateCode(secret, time.Now())
	if _, err := svc.VerifyAndEnable(ctx, user.ID, code); err != nil {
		t.Fatalf("VerifyAndEnable: %v", err)
	}

	// A few failures, then a success.
	for i := 0; i < 3; i++ {
		_, _ = svc.ValidateTOTP(ctx, user.ID, "000000")
	}
	if repo.users[user.ID].FailedLoginAttempts == 0 {
		t.Fatal("precondition: expected some recorded failures")
	}

	good, _ := totp.GenerateCode(secret, time.Now())
	valid, err := svc.ValidateTOTP(ctx, user.ID, good)
	if err != nil || !valid {
		t.Fatalf("valid code should succeed: valid=%v err=%v", valid, err)
	}
	if repo.users[user.ID].FailedLoginAttempts != 0 {
		t.Errorf("failure counter not reset after success: %d", repo.users[user.ID].FailedLoginAttempts)
	}
}

// A correct password does not clear failures counted against a 2FA account;
// only a successful second factor does.
func TestLogin_PasswordStepKeepsSecondFactorFailures(t *testing.T) {
	ctx := context.Background()
	repo := newMock2FAUserRepo()
	jwtMgr := jwt.NewManager("test-access-secret", "test-refresh-secret", 15*time.Minute, 7*24*time.Hour)
	twoFactor := service.NewTwoFactorService(repo, jwtMgr, nil)
	auth := service.NewAuthService(repo, newMockRefreshTokenRepo(), newMockPasswordResetRepo(),
		newMockEmailVerificationRepo(), jwtMgr, twoFactor, service.SessionPolicy{})

	user := createTestUserFor2FA(repo)
	user.EmailVerified = true
	secret, _, _ := twoFactor.SetupTOTP(ctx, user.ID)
	code, _ := totp.GenerateCode(secret, time.Now())
	if _, err := twoFactor.VerifyAndEnable(ctx, user.ID, code); err != nil {
		t.Fatalf("VerifyAndEnable: %v", err)
	}
	wrong := "000000"
	if wrong == code {
		wrong = "111111"
	}

	login := service.LoginInput{Email: user.Email, Password: "testpassword"}
	for attempt := 0; attempt < maxFailedLoginAttemptsForTest; attempt++ {
		if attempt%2 == 0 {
			if _, _, err := auth.Login(ctx, login); err != nil {
				t.Fatalf("attempt %d: password step: %v", attempt, err)
			}
		}
		if valid, _ := twoFactor.ValidateTOTP(ctx, user.ID, wrong); valid {
			t.Fatalf("attempt %d: wrong code accepted", attempt)
		}
	}

	fresh, _ := totp.GenerateCode(secret, time.Now())
	if _, err := twoFactor.ValidateTOTP(ctx, user.ID, fresh); !errors.Is(err, service.ErrAccountLocked) {
		t.Errorf("expected ErrAccountLocked after %d failed codes, got %v", maxFailedLoginAttemptsForTest, err)
	}
	if _, _, err := auth.Login(ctx, login); !errors.Is(err, service.ErrAccountLocked) {
		t.Errorf("expected password login to be locked, got %v", err)
	}
}

// Once a lock has expired, a single failure does not lock the account again.
func TestValidateTOTP_ExpiredLockRestartsCount(t *testing.T) {
	svc, repo := setup2FAService()
	ctx := context.Background()
	user := createTestUserFor2FA(repo)
	secret, _, _ := svc.SetupTOTP(ctx, user.ID)
	code, _ := totp.GenerateCode(secret, time.Now())
	if _, err := svc.VerifyAndEnable(ctx, user.ID, code); err != nil {
		t.Fatalf("VerifyAndEnable: %v", err)
	}

	expired := time.Now().Add(-time.Minute)
	user.FailedLoginAttempts = maxFailedLoginAttemptsForTest
	user.LockedUntil = &expired

	if _, err := svc.ValidateTOTP(ctx, user.ID, "000000"); err != nil {
		t.Fatalf("expected an attempt after the lock expired, got %v", err)
	}
	if repo.users[user.ID].FailedLoginAttempts != 1 || repo.users[user.ID].LockedUntil != nil {
		t.Errorf("count=%d locked=%v, want 1 and unlocked",
			repo.users[user.ID].FailedLoginAttempts, repo.users[user.ID].LockedUntil)
	}
}

// A successful code leaves no count behind.
func TestValidateTOTP_SuccessLeavesNoCount(t *testing.T) {
	svc, repo := setup2FAService()
	ctx := context.Background()
	user := createTestUserFor2FA(repo)
	secret, _, _ := svc.SetupTOTP(ctx, user.ID)
	code, _ := totp.GenerateCode(secret, time.Now())
	if _, err := svc.VerifyAndEnable(ctx, user.ID, code); err != nil {
		t.Fatalf("VerifyAndEnable: %v", err)
	}

	for i := 0; i < 2*maxFailedLoginAttemptsForTest; i++ {
		good, _ := totp.GenerateCode(secret, time.Now())
		valid, err := svc.ValidateTOTP(ctx, user.ID, good)
		if err != nil || !valid {
			t.Fatalf("login %d: valid=%v err=%v", i+1, valid, err)
		}
		if n := repo.users[user.ID].FailedLoginAttempts; n != 0 {
			t.Fatalf("count after successful login %d = %d, want 0", i+1, n)
		}
	}
}

const maxFailedLoginAttemptsForTest = 5
