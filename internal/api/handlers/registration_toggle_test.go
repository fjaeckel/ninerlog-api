package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fjaeckel/ninerlog-api/internal/api/errcode"
	"github.com/gin-gonic/gin"
)

func registerRequest(t *testing.T, h *APIHandler) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"email":"closed@example.com","password":"Password1234!","name":"Closed Door"}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/auth/register", bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")
	h.RegisterUser(c)
	return w
}

func authProvidersRegistration(t *testing.T, h *APIHandler) bool {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/v1/auth/providers", nil)
	h.GetAuthProviders(c)
	var body struct {
		RegistrationEnabled bool `json:"registrationEnabled"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return body.RegistrationEnabled
}

func TestRegisterUser_RefusedWhenRegistrationDisabled(t *testing.T) {
	h, users := setupTestHandler()
	h.SetRegistrationEnabled(false)

	w := registerRequest(t, h)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
	var resp struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Code != errcode.RegistrationDisabled {
		t.Errorf("code = %q, want %q", resp.Code, errcode.RegistrationDisabled)
	}
	if len(users.users) != 0 {
		t.Errorf("%d user(s) created while registration is disabled", len(users.users))
	}
}

func TestRegisterUser_AcceptedWhenReEnabled(t *testing.T) {
	h, _ := setupTestHandler()
	h.SetRegistrationEnabled(false)
	h.SetRegistrationEnabled(true)

	if w := registerRequest(t, h); w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", w.Code)
	}
}

func TestAuthProviders_ReportsRegistrationToggle(t *testing.T) {
	h, _ := setupTestHandler()
	if !authProvidersRegistration(t, h) {
		t.Error("registrationEnabled = false by default, want true")
	}

	h.SetRegistrationEnabled(false)
	if authProvidersRegistration(t, h) {
		t.Error("registrationEnabled = true with REGISTRATION_ENABLED=false, want false")
	}
}

func TestRegistrationOpen_OIDCModeWins(t *testing.T) {
	h, _ := oidcTestHandler(t)
	h.SetRegistrationEnabled(true)
	if h.registrationOpen() {
		t.Error("registrationOpen() = true in OIDC mode, want false")
	}
}
