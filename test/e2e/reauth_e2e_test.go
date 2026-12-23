//go:build e2e

package e2e_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
)

func requireErrorCode(t *testing.T, resp *Response, status int, code string) {
	t.Helper()
	requireStatus(t, resp, status)
	var body struct {
		Code string `json:"code"`
	}
	resp.MustJSON(t, &body)
	if body.Code != code {
		t.Fatalf("code = %q, want %q", body.Code, code)
	}
}

func TestPasskeyRegistrationConfirmsIdentity(t *testing.T) {
	const options = "/auth/webauthn/register/options"
	c := NewE2EClient(t)
	pw := "SecurePass123!"
	registerAndLogin(t, c, uniqueEmail("passkey-reauth"), pw, "Passkey Reauth")
	if c.GET("/auth/webauthn/credentials").StatusCode == http.StatusServiceUnavailable {
		t.Skip("passkeys are not configured")
	}

	requireStatus(t, c.POST(options, nil), http.StatusBadRequest)
	requireErrorCode(t, c.POST(options, map[string]string{"currentPassword": "WrongPass123!"}),
		http.StatusUnauthorized, "invalid_credentials")
	requireStatus(t, c.POST(options, map[string]string{"currentPassword": pw}), http.StatusOK)

	var setup struct {
		Secret string `json:"secret"`
	}
	resp := c.POST("/auth/2fa/setup", nil)
	requireStatus(t, resp, http.StatusOK)
	resp.MustJSON(t, &setup)
	code, err := totp.GenerateCode(setup.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	requireStatus(t, c.POST("/auth/2fa/verify", map[string]string{"code": code}), http.StatusOK)

	requireErrorCode(t, c.POST(options, map[string]string{"currentPassword": pw}),
		http.StatusUnauthorized, "two_factor_required")
	requireErrorCode(t, c.POST(options, map[string]string{"currentPassword": pw, "twoFactorCode": "wrong"}),
		http.StatusUnauthorized, "invalid_two_factor_code")
	requireStatus(t, c.POST(options, map[string]string{"currentPassword": pw, "twoFactorCode": code}), http.StatusOK)
}

func TestReauthLockout(t *testing.T) {
	c := NewE2EClient(t)
	email, pw := uniqueEmail("reauth-lock"), "SecurePass123!"
	registerAndLogin(t, c, email, pw, "Reauth Lock")

	wrong := map[string]string{"currentPassword": "WrongPass123!", "newPassword": "EvenMoreSecure456!"}
	for i := 0; i < 5; i++ {
		requireErrorCode(t, c.POST("/auth/change-password", wrong), http.StatusUnauthorized, "invalid_credentials")
	}

	requireStatus(t, c.POST("/auth/change-password",
		map[string]string{"currentPassword": pw, "newPassword": "EvenMoreSecure456!"}), http.StatusTooManyRequests)
	requireStatus(t, c.PATCH("/users/me",
		map[string]string{"email": uniqueEmail("reauth-moved"), "currentPassword": pw}), http.StatusTooManyRequests)

	requireStatus(t, c.GET("/users/me"), http.StatusOK)
	loginUser(t, NewE2EClient(t), email, pw)

	var result struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	ac := getAdminClient(t)
	resp := ac.GET("/admin/users?search=" + email)
	requireStatus(t, resp, http.StatusOK)
	resp.MustJSON(t, &result)
	if len(result.Data) != 1 {
		t.Fatalf("found %d users, want 1", len(result.Data))
	}
	requireStatus(t, ac.POST("/admin/users/"+result.Data[0].ID+"/unlock", nil), http.StatusOK)
	requireStatus(t, c.POST("/auth/change-password",
		map[string]string{"currentPassword": pw, "newPassword": "EvenMoreSecure456!"}), http.StatusNoContent)
}

func TestSecurityNoticeEmails(t *testing.T) {
	c := NewE2EClient(t)
	email, pw := uniqueEmail("notice"), "SecurePass123!"
	registerAndLogin(t, c, email, pw, "Notice User")

	var setup struct {
		Secret string `json:"secret"`
	}
	resp := c.POST("/auth/2fa/setup", nil)
	requireStatus(t, resp, http.StatusOK)
	resp.MustJSON(t, &setup)
	code, err := totp.GenerateCode(setup.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	requireStatus(t, c.POST("/auth/2fa/verify", map[string]string{"code": code}), http.StatusOK)
	requireStatus(t, c.POST("/auth/2fa/disable", map[string]string{"password": pw}), http.StatusNoContent)
	mailpitRequireEmail(t, email, "Two-factor authentication was turned off")

	newPw := "EvenMoreSecure456!"
	requireStatus(t, c.POST("/auth/change-password",
		map[string]string{"currentPassword": pw, "newPassword": newPw}), http.StatusNoContent)
	if msg := mailpitRequireEmail(t, email, "Your password was changed"); !strings.Contains(msg.HTML, "changed in the account settings") {
		t.Errorf("unexpected body: %s", msg.HTML)
	}

	c.SetToken(loginUser(t, c, email, newPw).AccessToken)
	moved := uniqueEmail("notice-moved")
	requireStatus(t, c.PATCH("/users/me",
		map[string]string{"email": moved, "currentPassword": newPw}), http.StatusOK)
	mailpitRequireEmail(t, email, "Your email address was changed")
	if mailpitFindEmail(t, moved, "Your email address was changed") != nil {
		t.Error("notice was sent to the new address")
	}

	requireStatus(t, c.PATCH("/users/me",
		map[string]string{"email": uniqueEmail("notice-again"), "currentPassword": newPw}), http.StatusOK)
	if mailpitFindEmail(t, moved, "Your email address was changed") != nil {
		t.Error("notice was sent to an unverified address")
	}
}
