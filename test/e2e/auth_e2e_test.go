//go:build e2e

package e2e_test

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAuthRegistration(t *testing.T) {
	c := NewE2EClient(t)

	t.Run("register with valid data", func(t *testing.T) {
		email := uniqueEmail("reg-valid")
		auth := registerUser(t, c, email, "SecurePass123!", "Test User")
		if auth.AccessToken == "" {
			t.Error("Expected accessToken")
		}
		if auth.RefreshToken == "" {
			t.Error("Expected refreshToken")
		}
		if auth.User.Email != email {
			t.Errorf("Expected email %s, got %s", email, auth.User.Email)
		}
	})

	t.Run("register duplicate email returns 409", func(t *testing.T) {
		email := uniqueEmail("reg-dup")
		registerUser(t, c, email, "SecurePass123!", "First")
		resp := c.POST("/auth/register", map[string]string{"email": email, "password": "SecurePass123!", "name": "Second"})
		assertStatus(t, resp, http.StatusConflict)
	})

	// The API validates password length (12-72 chars) and character classes.
	t.Run("register with short password should return 400", func(t *testing.T) {
		resp := c.POST("/auth/register", map[string]string{"email": uniqueEmail("short-pw"), "password": "short", "name": "Test"})
		assertStatus(t, resp, http.StatusBadRequest)
	})

	t.Run("register with 11-char password should return 400", func(t *testing.T) {
		resp := c.POST("/auth/register", map[string]string{"email": uniqueEmail("11char-pw"), "password": "Abcdefghi1!", "name": "Test"})
		assertStatus(t, resp, http.StatusBadRequest)
	})

	t.Run("register with 12-char password should succeed", func(t *testing.T) {
		resp := c.POST("/auth/register", map[string]string{"email": uniqueEmail("12char-pw"), "password": "Abcdefghij1!", "name": "Test"})
		requireStatus(t, resp, http.StatusCreated)
	})

	// Long enough, but each of these misses one required character class.
	for name, password := range map[string]string{
		"no-lowercase": "ABCDEFGHIJ1!",
		"no-uppercase": "abcdefghij1!",
		"no-digit":     "Abcdefghijk!",
		"no-special":   "Abcdefghij12",
	} {
		t.Run("register with password missing "+name+" returns 400", func(t *testing.T) {
			resp := c.POST("/auth/register", map[string]string{"email": uniqueEmail(name), "password": password, "name": "Test"})
			assertStatus(t, resp, http.StatusBadRequest)
		})
	}

	t.Run("register with empty email returns 400", func(t *testing.T) {
		resp := c.POST("/auth/register", map[string]string{"email": "", "password": "SecurePass123!", "name": "Test"})
		assertStatus(t, resp, http.StatusBadRequest)
	})

	t.Run("register with empty name should return 400", func(t *testing.T) {
		resp := c.POST("/auth/register", map[string]string{"email": uniqueEmail("no-name"), "password": "SecurePass123!", "name": ""})
		assertStatus(t, resp, http.StatusBadRequest)
	})

	t.Run("register with missing fields should return 400", func(t *testing.T) {
		resp := c.POST("/auth/register", map[string]string{"email": uniqueEmail("missing")})
		assertStatus(t, resp, http.StatusBadRequest)
	})

	t.Run("register email should be case insensitive", func(t *testing.T) {
		email := uniqueEmail("case")
		registerUser(t, c, email, "SecurePass123!", "Test")
		resp := c.POST("/auth/register", map[string]string{"email": strings.ToUpper(email), "password": "SecurePass123!", "name": "Other"})
		assertStatus(t, resp, http.StatusConflict)
	})

	t.Run("register persists preferredLocale", func(t *testing.T) {
		ac := NewE2EClient(t)
		email := uniqueEmail("reg-locale")
		resp := ac.POST("/auth/register", map[string]string{
			"email": email, "password": "SecurePass123!", "name": "Locale User", "preferredLocale": "de",
		})
		requireStatus(t, resp, http.StatusCreated)

		// The verification email carries the preferredLocale's German subject.
		token := extractVerificationTokenSubject(t, email, "E-Mail-Adresse bestätigen")
		verifyResp := ac.POST("/auth/verify-email", map[string]string{"token": token})
		requireStatus(t, verifyResp, http.StatusOK)
		auth := loginUser(t, ac, email, "SecurePass123!")
		ac.SetToken(auth.AccessToken)

		meResp := ac.GET("/users/me")
		requireStatus(t, meResp, http.StatusOK)
		var u map[string]interface{}
		meResp.MustJSON(t, &u)
		if u["preferredLocale"] != "de" {
			t.Errorf("Expected preferredLocale 'de', got %v", u["preferredLocale"])
		}
	})

	t.Run("register defaults preferredLocale to en when omitted", func(t *testing.T) {
		ac := NewE2EClient(t)
		email := uniqueEmail("reg-locale-default")
		auth := registerUser(t, ac, email, "SecurePass123!", "Default Locale User")
		ac.SetToken(auth.AccessToken)

		meResp := ac.GET("/users/me")
		requireStatus(t, meResp, http.StatusOK)
		var u map[string]interface{}
		meResp.MustJSON(t, &u)
		if u["preferredLocale"] != "en" {
			t.Errorf("Expected default preferredLocale 'en', got %v", u["preferredLocale"])
		}
	})
}

func TestAuthLogin(t *testing.T) {
	c := NewE2EClient(t)
	email := uniqueEmail("login")
	pw := "SecurePass123!"
	registerUser(t, c, email, pw, "Login Test")

	t.Run("login correct credentials", func(t *testing.T) {
		auth := loginUser(t, c, email, pw)
		if auth.AccessToken == "" {
			t.Error("Expected accessToken")
		}
	})

	t.Run("login wrong password returns 401", func(t *testing.T) {
		resp := c.POST("/auth/login", map[string]string{"email": email, "password": "Wrong123!"})
		assertStatus(t, resp, http.StatusUnauthorized)
	})

	t.Run("login nonexistent email returns 401", func(t *testing.T) {
		resp := c.POST("/auth/login", map[string]string{"email": "noone@x.com", "password": pw})
		assertStatus(t, resp, http.StatusUnauthorized)
	})
}

func TestAuthTokenRefresh(t *testing.T) {
	c := NewE2EClient(t)
	auth := registerUser(t, c, uniqueEmail("refresh"), "SecurePass123!", "Refresh")

	t.Run("refresh with valid token", func(t *testing.T) {
		resp := c.POST("/auth/refresh", map[string]string{"refreshToken": auth.RefreshToken})
		requireStatus(t, resp, http.StatusOK)
		var newAuth AuthResponseBody
		resp.MustJSON(t, &newAuth)
		if newAuth.AccessToken == "" {
			t.Error("Expected new accessToken")
		}
		if newAuth.RefreshToken == auth.RefreshToken {
			t.Error("Expected token rotation")
		}
	})

	t.Run("refresh with a just-rotated token succeeds inside the grace window", func(t *testing.T) {
		resp := c.POST("/auth/refresh", map[string]string{"refreshToken": auth.RefreshToken})
		requireStatus(t, resp, http.StatusOK)
		var graced AuthResponseBody
		resp.MustJSON(t, &graced)
		if graced.RefreshToken == "" {
			t.Error("Expected a refresh token from the grace path")
		}
	})

	t.Run("replaying a rotated token after the grace window fails", func(t *testing.T) {
		// The e2e stack runs with REFRESH_REUSE_GRACE=1s.
		time.Sleep(refreshReuseGrace + 500*time.Millisecond)
		resp := c.POST("/auth/refresh", map[string]string{"refreshToken": auth.RefreshToken})
		assertStatus(t, resp, http.StatusUnauthorized)
	})

	t.Run("refresh invalid token fails", func(t *testing.T) {
		resp := c.POST("/auth/refresh", map[string]string{"refreshToken": "invalid.token"})
		assertStatus(t, resp, http.StatusUnauthorized)
	})
}

func TestAuthChangePassword(t *testing.T) {
	c := NewE2EClient(t)
	email := uniqueEmail("chpw")
	oldPw := "OldPassword123!"
	newPw := "NewPassword456!"
	auth := registerUser(t, c, email, oldPw, "PW Change")
	c.SetToken(auth.AccessToken)

	t.Run("change password success", func(t *testing.T) {
		resp := c.POST("/auth/change-password", map[string]string{"currentPassword": oldPw, "newPassword": newPw})
		assertStatus(t, resp, http.StatusNoContent)
	})

	t.Run("login with new password", func(t *testing.T) {
		a := loginUser(t, c, email, newPw)
		if a.AccessToken == "" {
			t.Error("Expected accessToken")
		}
	})

	t.Run("login with old password fails", func(t *testing.T) {
		resp := c.POST("/auth/login", map[string]string{"email": email, "password": oldPw})
		assertStatus(t, resp, http.StatusUnauthorized)
	})

	t.Run("change password with wrong current fails", func(t *testing.T) {
		a := loginUser(t, c, email, newPw)
		c.SetToken(a.AccessToken)
		resp := c.POST("/auth/change-password", map[string]string{"currentPassword": "Wrong!", "newPassword": "Another789!"})
		if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusBadRequest {
			t.Errorf("Expected 401/400, got %d", resp.StatusCode)
		}
	})

	t.Run("change password without auth returns 401", func(t *testing.T) {
		c.ClearToken()
		resp := c.POST("/auth/change-password", map[string]string{"currentPassword": newPw, "newPassword": "X"})
		assertStatus(t, resp, http.StatusUnauthorized)
	})
}

func TestAuthProtectedEndpoints(t *testing.T) {
	c := NewE2EClient(t)

	t.Run("no token returns 401", func(t *testing.T) {
		c.ClearToken()
		assertStatus(t, c.GET("/users/me"), http.StatusUnauthorized)
	})

	t.Run("invalid token returns 401", func(t *testing.T) {
		c.SetToken("invalid.jwt.token")
		assertStatus(t, c.GET("/users/me"), http.StatusUnauthorized)
	})

	t.Run("public endpoints work without auth", func(t *testing.T) {
		c.ClearToken()
		resp := c.GET("/airports/search?q=EDNY")
		if resp.StatusCode == http.StatusUnauthorized {
			t.Error("Airport search should be public")
		}
	})
}

func TestEmailVerification(t *testing.T) {
	c := NewE2EClient(t)

	t.Run("register sends verification email", func(t *testing.T) {
		email := uniqueEmail("verify-send")
		mailpitDeleteAll(t)
		resp := c.POST("/auth/register", map[string]string{
			"email": email, "password": "SecurePass123!", "name": "Verify Send",
		})
		requireStatus(t, resp, http.StatusCreated)
		// Body should not contain tokens — only registration confirmation.
		var body map[string]any
		resp.MustJSON(t, &body)
		if _, hasAccess := body["accessToken"]; hasAccess {
			t.Errorf("Expected no accessToken in register response, got %v", body)
		}
		// A verification email must be delivered.
		_ = mailpitRequireEmail(t, email, "Confirm your email")
	})

	t.Run("login before verification returns 403 with code email_not_verified", func(t *testing.T) {
		email := uniqueEmail("verify-block")
		pw := "SecurePass123!"
		resp := c.POST("/auth/register", map[string]string{
			"email": email, "password": pw, "name": "Blocked",
		})
		requireStatus(t, resp, http.StatusCreated)

		loginResp := c.POST("/auth/login", map[string]string{"email": email, "password": pw})
		assertStatus(t, loginResp, http.StatusForbidden)
		var errBody struct {
			Code string `json:"code"`
		}
		loginResp.MustJSON(t, &errBody)
		if errBody.Code != "email_not_verified" {
			t.Errorf("Expected error code 'email_not_verified', got %q (body: %s)", errBody.Code, string(loginResp.Body))
		}
	})

	t.Run("verify-email confirms the address, issues no session and unlocks login", func(t *testing.T) {
		email := uniqueEmail("verify-ok")
		pw := "SecurePass123!"
		resp := c.POST("/auth/register", map[string]string{
			"email": email, "password": pw, "name": "Verify OK",
		})
		requireStatus(t, resp, http.StatusCreated)

		token := extractVerificationToken(t, email)
		verifyResp := c.POST("/auth/verify-email", map[string]string{"token": token})
		requireStatus(t, verifyResp, http.StatusOK)
		var body map[string]interface{}
		verifyResp.MustJSON(t, &body)
		if body["email"] != email {
			t.Errorf("Expected email %q in verify-email response, got %v", email, body["email"])
		}
		for _, key := range []string{"accessToken", "refreshToken"} {
			if _, ok := body[key]; ok {
				t.Errorf("verify-email response must not carry %s", key)
			}
		}

		// Login is now permitted.
		ok := loginUser(t, c, email, pw)
		if ok.AccessToken == "" {
			t.Error("Expected login to succeed after verification")
		}
	})

	t.Run("verify-email with invalid token returns 400", func(t *testing.T) {
		resp := c.POST("/auth/verify-email", map[string]string{"token": "not-a-real-token"})
		assertStatus(t, resp, http.StatusBadRequest)
	})

	t.Run("verify-email rejects already-used token", func(t *testing.T) {
		email := uniqueEmail("verify-reuse")
		resp := c.POST("/auth/register", map[string]string{
			"email": email, "password": "SecurePass123!", "name": "Reuse",
		})
		requireStatus(t, resp, http.StatusCreated)
		token := extractVerificationToken(t, email)
		first := c.POST("/auth/verify-email", map[string]string{"token": token})
		requireStatus(t, first, http.StatusOK)
		second := c.POST("/auth/verify-email", map[string]string{"token": token})
		assertStatus(t, second, http.StatusBadRequest)
	})

	t.Run("resend verification always returns 204", func(t *testing.T) {
		// Unverified user: should send a new email.
		email := uniqueEmail("verify-resend")
		mailpitDeleteAll(t)
		regResp := c.POST("/auth/register", map[string]string{
			"email": email, "password": "SecurePass123!", "name": "Resend",
		})
		requireStatus(t, regResp, http.StatusCreated)
		// Drain the original verification email; the next assertion sees only
		// the resent one.
		_ = mailpitRequireEmail(t, email, "Confirm your email")
		mailpitDeleteAll(t)

		resendResp := c.POST("/auth/verify-email/resend", map[string]string{"email": email})
		assertStatus(t, resendResp, http.StatusNoContent)
		_ = mailpitRequireEmail(t, email, "Confirm your email")

		// Unknown email: still 204, no enumeration.
		unknownResp := c.POST("/auth/verify-email/resend", map[string]string{
			"email": uniqueEmail("verify-unknown"),
		})
		assertStatus(t, unknownResp, http.StatusNoContent)
	})
}
