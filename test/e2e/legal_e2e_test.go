//go:build e2e

package e2e_test

import (
	"net/http"
	"os"
	"testing"
)

type legalRefBody struct {
	Type    string `json:"type"`
	Version string `json:"version"`
}

type legalStatusBody struct {
	AcceptanceRequired bool `json:"acceptanceRequired"`
	Documents          []struct {
		legalRefBody
		Accepted   bool    `json:"accepted"`
		AcceptedAt *string `json:"acceptedAt"`
	} `json:"documents"`
}

var currentLegalDocuments = []legalRefBody{
	{Type: "terms", Version: "2026-02-01"},
	{Type: "privacy", Version: "2026-01-01"},
}

// legalURL is the API instance that publishes test/e2e/testdata/legal. It
// shares the main instance's database.
func legalURL() string {
	if url := os.Getenv("E2E_LEGAL_API_URL"); url != "" {
		return url
	}
	return "http://localhost:3334"
}

func legalRequest(t *testing.T, c *E2EClient, method, path string, body interface{}) *Response {
	t.Helper()
	return c.doURL(method, legalURL()+"/api/v1"+path, body)
}

func loginLegal(t *testing.T, c *E2EClient, email string) {
	t.Helper()
	resp := legalRequest(t, c, "POST", "/auth/login", map[string]string{"email": email, "password": "SecurePass123!"})
	requireStatus(t, resp, http.StatusOK)
	var auth AuthResponseBody
	resp.MustJSON(t, &auth)
	c.SetToken(auth.AccessToken)
}

func assertRefused(t *testing.T, resp *Response, status int, code string) {
	t.Helper()
	assertStatus(t, resp, status)
	assertErrorCode(t, resp, code)
}

func TestLegal_NoDocumentsRequiresNothing(t *testing.T) {
	c := NewE2EClient(t)
	resp := c.GET("/legal")
	assertStatus(t, resp, http.StatusOK)
	var overview struct {
		Documents []legalRefBody `json:"documents"`
		Retention struct {
			EndedSessionHours  int `json:"endedSessionHours"`
			DeletionMarkerDays int `json:"deletionMarkerDays"`
		} `json:"retention"`
	}
	resp.MustJSON(t, &overview)
	if len(overview.Documents) != 0 {
		t.Errorf("documents = %v, want none", overview.Documents)
	}
	if overview.Retention.EndedSessionHours == 0 || overview.Retention.DeletionMarkerDays == 0 {
		t.Errorf("retention periods missing: %s", resp.Body)
	}
	assertStatus(t, c.GET("/legal/terms"), http.StatusNotFound)

	registerAndLogin(t, c, uniqueEmail("legal-none"), "SecurePass123!", "No Documents")
	var status legalStatusBody
	c.GET("/users/me/legal").MustJSON(t, &status)
	if status.AcceptanceRequired || len(status.Documents) != 0 {
		t.Errorf("status = %+v, want nothing required", status)
	}
}

func TestLegal_PublicDocuments(t *testing.T) {
	c := NewE2EClient(t)

	resp := legalRequest(t, c, "GET", "/legal", nil)
	assertStatus(t, resp, http.StatusOK)
	var overview struct {
		Documents []legalRefBody `json:"documents"`
	}
	resp.MustJSON(t, &overview)
	if len(overview.Documents) != 2 {
		t.Fatalf("documents = %v, want terms and privacy", overview.Documents)
	}

	var doc struct {
		Version, Language, Title string
		Versions                 []string
	}
	legalRequest(t, c, "GET", "/legal/terms?language=de", nil).MustJSON(t, &doc)
	if doc.Version != "2026-02-01" || doc.Language != "de" || doc.Title != "Nutzungsbedingungen" {
		t.Errorf("document = %+v", doc)
	}
	if len(doc.Versions) != 2 {
		t.Errorf("versions = %v, want the two in effect", doc.Versions)
	}
	assertStatus(t, legalRequest(t, c, "GET", "/legal/terms?version=2999-01-01", nil), http.StatusNotFound)

	var diff struct {
		From, To, Language string
		Changes            []struct {
			Kind, Section string
			Segments      []struct{ Kind, Text string }
		}
	}
	legalRequest(t, c, "GET", "/legal/terms/changes?from=2026-01-01&language=de", nil).MustJSON(t, &diff)
	if diff.Language != "en" || diff.To != "2026-02-01" || len(diff.Changes) != 1 {
		t.Fatalf("changes = %+v", diff)
	}
	change := diff.Changes[0]
	if change.Kind != "changed" || change.Section != "The service" {
		t.Errorf("change = %+v", change)
	}
}

func TestLegal_RegistrationRequiresCurrentVersions(t *testing.T) {
	c := NewE2EClient(t)
	email := uniqueEmail("legal-register")
	body := map[string]interface{}{"email": email, "password": "SecurePass123!", "name": "Legal Register"}

	assertRefused(t, legalRequest(t, c, "POST", "/auth/register", body), http.StatusForbidden, "legal_acceptance_required")

	body["acceptedDocuments"] = []legalRefBody{{Type: "terms", Version: "2026-01-01"}, currentLegalDocuments[1]}
	assertRefused(t, legalRequest(t, c, "POST", "/auth/register", body), http.StatusForbidden, "legal_acceptance_required")

	body["acceptedDocuments"] = currentLegalDocuments
	assertStatus(t, legalRequest(t, c, "POST", "/auth/register", body), http.StatusCreated)

	token := extractVerificationToken(t, email)
	assertStatus(t, c.POST("/auth/verify-email", map[string]string{"token": token}), http.StatusOK)
	loginLegal(t, c, email)
	var status legalStatusBody
	legalRequest(t, c, "GET", "/users/me/legal", nil).MustJSON(t, &status)
	if status.AcceptanceRequired || len(status.Documents) != 2 || status.Documents[0].AcceptedAt == nil {
		t.Errorf("status after registration = %+v", status)
	}
	assertStatus(t, legalRequest(t, c, "GET", "/flights", nil), http.StatusOK)
}

func TestLegal_ExistingAccountIsAskedAfterLogin(t *testing.T) {
	c := NewE2EClient(t)
	email := uniqueEmail("legal-existing")
	registerAndLogin(t, c, email, "SecurePass123!", "Legal Existing")
	loginLegal(t, c, email)

	assertRefused(t, legalRequest(t, c, "GET", "/flights", nil), http.StatusForbidden, "legal_acceptance_required")
	assertRefused(t, legalRequest(t, c, "PATCH", "/users/me", map[string]string{"name": "X"}),
		http.StatusForbidden, "legal_acceptance_required")

	for _, path := range []string{"/users/me", "/users/me/data", "/exports/csv", "/auth/sessions"} {
		if resp := legalRequest(t, c, "GET", path, nil); resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s before acceptance = %d, want 200", path, resp.StatusCode)
		}
	}

	// Attached files are in no export, so they stay readable.
	licID := createFileTestLicense(t, c, "LEGAL-001")
	base := "/licenses/" + licID + "/files"
	upload := uploadDocumentFile(t, c, base, "scan.png", "image/png", "", e2ePNG(t, 60, 40))
	requireStatus(t, upload, http.StatusCreated)
	var file struct {
		ID string `json:"id"`
	}
	upload.MustJSON(t, &file)
	for _, path := range []string{"/licenses", "/credentials", base, base + "/" + file.ID} {
		assertStatus(t, legalRequest(t, c, "GET", path, nil), http.StatusOK)
	}
	assertRefused(t, legalRequest(t, c, "DELETE", base+"/"+file.ID, nil), http.StatusForbidden, "legal_acceptance_required")
	assertRefused(t, legalRequest(t, c, "GET", "/licenses/"+licID, nil), http.StatusForbidden, "legal_acceptance_required")

	outdated := map[string]interface{}{"documents": []legalRefBody{{Type: "terms", Version: "2026-01-01"}}}
	assertRefused(t, legalRequest(t, c, "POST", "/users/me/legal", outdated), http.StatusConflict, "legal_version_outdated")

	resp := legalRequest(t, c, "POST", "/users/me/legal", map[string]interface{}{"documents": currentLegalDocuments})
	assertStatus(t, resp, http.StatusOK)
	var status legalStatusBody
	resp.MustJSON(t, &status)
	if status.AcceptanceRequired {
		t.Errorf("status after acceptance = %+v", status)
	}
	assertStatus(t, legalRequest(t, c, "GET", "/flights", nil), http.StatusOK)
}

func TestLegal_AccountCanBeDeletedWithoutAcceptance(t *testing.T) {
	c := NewE2EClient(t)
	email := uniqueEmail("legal-delete")
	registerAndLogin(t, c, email, "SecurePass123!", "Legal Delete")
	loginLegal(t, c, email)
	resp := legalRequest(t, c, "DELETE", "/users/me", map[string]string{"password": "SecurePass123!"})
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete account = %d: %s", resp.StatusCode, resp.Body)
	}
}
