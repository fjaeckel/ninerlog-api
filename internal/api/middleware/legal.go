package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/fjaeckel/ninerlog-api/internal/api/errcode"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// LegalAcceptanceCheck reports whether a user still has to accept a current
// legal document.
type LegalAcceptanceCheck func(ctx context.Context, userID uuid.UUID) (bool, error)

// legalExempt reports whether an operation stays open before acceptance:
// signing in and out, the acceptance itself, and reading, exporting and
// deleting one's own account and data, attached files included.
func legalExempt(method, path string) bool {
	switch {
	case strings.HasPrefix(path, "/auth/"), path == "/users/me/legal":
		return true
	case path == "/users/me", path == "/users/me/data":
		return method == http.MethodGet || method == http.MethodDelete
	case strings.HasPrefix(path, "/exports/"),
		path == "/licenses", strings.HasPrefix(path, "/licenses/:licenseId/files"),
		path == "/credentials", strings.HasPrefix(path, "/credentials/:credentialId/files"):
		return method == http.MethodGet
	}
	return false
}

// RequireLegalAcceptance answers 403 legal_acceptance_required to
// authenticated requests of users who have not accepted the current legal
// documents, and 503 when that cannot be read. Public paths pass.
func RequireLegalAcceptance(required LegalAcceptanceCheck) gin.HandlerFunc {
	return func(c *gin.Context) {
		v, _ := c.Get(UserIDKey)
		userID, ok := v.(uuid.UUID)
		path := c.FullPath()
		if idx := strings.Index(path, "/api/v1"); idx >= 0 {
			path = path[idx+len("/api/v1"):]
		}
		if !ok || legalExempt(c.Request.Method, path) {
			c.Next()
			return
		}

		missing, err := required(c.Request.Context(), userID)
		if err != nil {
			slog.Error("legal acceptance lookup failed", "user_id", userID, "error", err)
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "Acceptance state unavailable"})
			return
		}
		if missing {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "Accept the current terms and privacy policy to continue. If this app does not offer it, sign in to NinerLog in a web browser.",
				"code":  errcode.LegalAcceptanceRequired,
			})
			return
		}
		c.Next()
	}
}
