package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

func setupReauth() (*service.AuthService, *service.TwoFactorService, *mock2FAUserRepo, uuid.UUID) {
	twoFactor, repo := setup2FAService()
	user := createTestUserFor2FA(repo)
	pw, err := bcrypt.GenerateFromPassword([]byte("testpassword"), bcrypt.MinCost)
	if err != nil {
		panic(err)
	}
	user.PasswordHash = string(pw)
	auth := service.NewAuthService(repo, nil, nil, nil, nil, twoFactor, service.SessionPolicy{})
	return auth, twoFactor, repo, user.ID
}

func TestConfirmIdentity_LocksAfterFiveWrongPasswords(t *testing.T) {
	auth, _, repo, id := setupReauth()
	ctx := context.Background()

	for i := 1; i <= 5; i++ {
		if err := auth.ConfirmIdentity(ctx, id, "wrong", ""); !errors.Is(err, service.ErrInvalidCredentials) {
			t.Fatalf("attempt %d: err = %v, want ErrInvalidCredentials", i, err)
		}
	}
	if err := auth.ConfirmIdentity(ctx, id, "testpassword", ""); !errors.Is(err, service.ErrReauthLocked) {
		t.Fatalf("correct password while locked: err = %v, want ErrReauthLocked", err)
	}
	if u := repo.users[id]; u.FailedLoginAttempts != 0 || u.LockedUntil != nil {
		t.Errorf("login lockout touched: attempts=%d lockedUntil=%v", u.FailedLoginAttempts, u.LockedUntil)
	}
}

func TestConfirmIdentity_CorrectPasswordClearsCount(t *testing.T) {
	auth, _, _, id := setupReauth()
	ctx := context.Background()

	for round := 0; round < 2; round++ {
		for i := 0; i < 4; i++ {
			_ = auth.ConfirmIdentity(ctx, id, "wrong", "")
		}
		if err := auth.ConfirmIdentity(ctx, id, "testpassword", ""); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
	}
}

func TestConfirmIdentity_LockIsSharedAcrossOperations(t *testing.T) {
	auth, twoFactor, repo, id := setupReauth()
	ctx := context.Background()
	repo.users[id].TwoFactorEnabled = true

	_ = auth.VerifyPassword(ctx, id, "wrong")
	_ = auth.ChangePassword(ctx, id, "wrong", "irrelevant")
	_ = auth.DeleteUser(ctx, id, "wrong")
	_ = twoFactor.Disable(ctx, id, "wrong")
	_ = auth.ConfirmIdentity(ctx, id, "wrong", "")

	if err := auth.VerifyPassword(ctx, id, "testpassword"); !errors.Is(err, service.ErrReauthLocked) {
		t.Errorf("VerifyPassword err = %v, want ErrReauthLocked", err)
	}
	if err := twoFactor.Disable(ctx, id, "testpassword"); !errors.Is(err, service.ErrReauthLocked) {
		t.Errorf("Disable err = %v, want ErrReauthLocked", err)
	}
	if err := auth.DeleteUser(ctx, id, "testpassword"); !errors.Is(err, service.ErrReauthLocked) {
		t.Errorf("DeleteUser err = %v, want ErrReauthLocked", err)
	}
}

func TestConfirmIdentity_RequiresSecondFactor(t *testing.T) {
	auth, twoFactor, _, id := setupReauth()
	ctx := context.Background()
	secret, _, err := twoFactor.SetupTOTP(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	code, _ := totp.GenerateCode(secret, time.Now())
	recovery, err := twoFactor.VerifyAndEnable(ctx, id, code)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, password, code string
		want                 error
	}{
		{"wrong password hides the 2FA state", "wrong", "", service.ErrInvalidCredentials},
		{"missing code", "testpassword", " ", service.ErrTwoFactorRequired},
		{"wrong code", "testpassword", "abcdef", service.ErrInvalidTOTPCode},
		{"TOTP code", "testpassword", code, nil},
		{"recovery code", "testpassword", recovery[0], nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := auth.ConfirmIdentity(ctx, id, tc.password, tc.code); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}
