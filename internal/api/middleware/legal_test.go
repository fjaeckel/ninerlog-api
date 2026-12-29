package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fjaeckel/ninerlog-api/internal/api/errcode"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func legalRouter(check LegalAcceptanceCheck) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(AuthMiddleware(newTestJWTManager(), []string{"/legal"}))
	api.Use(RequireLegalAcceptance(check))
	ok := func(c *gin.Context) { c.Status(http.StatusOK) }
	for _, path := range []string{"/legal", "/auth/logout", "/auth/sessions", "/users/me", "/users/me/data",
		"/users/me/legal", "/exports/csv", "/flights", "/flights/:flightId", "/users/me/baseline", "/admin/stats",
		"/licenses", "/licenses/:licenseId", "/licenses/:licenseId/files", "/licenses/:licenseId/files/:fileId",
		"/credentials", "/credentials/:credentialId", "/credentials/:credentialId/files", "/credentials/:credentialId/files/:fileId"} {
		api.Any(path, ok)
	}
	return r
}

func legalCall(t *testing.T, r *gin.Engine, method, path string, authed bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1"+path, nil)
	if authed {
		token, _, _ := accessToken(t)
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestRequireLegalAcceptance(t *testing.T) {
	r := legalRouter(func(context.Context, uuid.UUID) (bool, error) { return true, nil })
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/auth/sessions", 200},
		{"POST", "/auth/logout", 200},
		{"GET", "/users/me/legal", 200},
		{"POST", "/users/me/legal", 200},
		{"GET", "/users/me", 200},
		{"DELETE", "/users/me", 200},
		{"PATCH", "/users/me", 403},
		{"GET", "/users/me/data", 200},
		{"DELETE", "/users/me/data", 200},
		{"POST", "/users/me/data", 403},
		{"GET", "/exports/csv", 200},
		{"GET", "/licenses", 200},
		{"POST", "/licenses", 403},
		{"GET", "/licenses/1", 403},
		{"GET", "/licenses/1/files", 200},
		{"GET", "/licenses/1/files/2", 200},
		{"POST", "/licenses/1/files", 403},
		{"DELETE", "/licenses/1/files/2", 403},
		{"GET", "/credentials", 200},
		{"GET", "/credentials/1/files/2", 200},
		{"PUT", "/credentials/1", 403},
		{"GET", "/flights", 403},
		{"POST", "/flights", 403},
		{"GET", "/flights/exports", 403},
		{"GET", "/users/me/baseline", 403},
		{"GET", "/admin/stats", 403},
	} {
		w := legalCall(t, r, tc.method, tc.path, true)
		if w.Code != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, w.Code, tc.want)
		}
		if tc.want == 403 && !strings.Contains(w.Body.String(), errcode.LegalAcceptanceRequired) {
			t.Errorf("%s %s: no code in %s", tc.method, tc.path, w.Body)
		}
	}
	if w := legalCall(t, r, "GET", "/legal", false); w.Code != 200 {
		t.Errorf("public path = %d, want 200", w.Code)
	}
}

func TestRequireLegalAcceptance_AcceptedAndUnknown(t *testing.T) {
	r := legalRouter(func(context.Context, uuid.UUID) (bool, error) { return false, nil })
	if w := legalCall(t, r, "GET", "/flights", true); w.Code != 200 {
		t.Errorf("accepted = %d, want 200", w.Code)
	}
	r = legalRouter(func(context.Context, uuid.UUID) (bool, error) { return false, errors.New("db down") })
	if w := legalCall(t, r, "GET", "/flights", true); w.Code != 503 {
		t.Errorf("unreadable state = %d, want 503", w.Code)
	}
}
