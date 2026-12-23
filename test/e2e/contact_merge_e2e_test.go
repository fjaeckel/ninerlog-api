//go:build e2e

package e2e_test

import (
	"strings"
	"testing"
)

type e2eMergeResult struct {
	Contact                e2eContact `json:"contact"`
	ContactsMerged         int        `json:"contactsMerged"`
	CrewEntriesUpdated     int        `json:"crewEntriesUpdated"`
	InstructorNamesUpdated int        `json:"instructorNamesUpdated"`
	FlightsUpdated         int        `json:"flightsUpdated"`
	SignedFlightsSkipped   int        `json:"signedFlightsSkipped"`
	DryRun                 bool       `json:"dryRun"`
}

// createContact adds a contact and returns it.
func createContact(t *testing.T, c *E2EClient, body map[string]interface{}) e2eContact {
	t.Helper()
	r := c.POST("/contacts", body)
	requireStatus(t, r, 201)
	var out e2eContact
	r.MustJSON(t, &out)
	return out
}

// TestContactMerge covers a preview followed by the merge itself.
func TestContactMerge(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("cnt-merge"), "SecurePass123!", "Merge")

	full := createContact(t, c, map[string]interface{}{"name": "Hans Meier", "email": "hans@example.com"})
	short := createContact(t, c, map[string]interface{}{"name": "Meier", "email": "other@example.com", "phone": "+49 170 1"})
	first, _ := createFlightWithCrew(t, c, "D-EMRA", []map[string]interface{}{{"name": "Meier", "role": "Instructor"}})
	createFlightWithCrew(t, c, "D-EMRB", []map[string]interface{}{{"name": "Hans Meier", "role": "PIC"}})

	path := "/contacts/" + full.ID + "/merge"
	run := func(dryRun bool) e2eMergeResult {
		t.Helper()
		r := c.POST(path, map[string]interface{}{"sourceIds": []string{short.ID}, "dryRun": dryRun})
		requireStatus(t, r, 200)
		var out e2eMergeResult
		r.MustJSON(t, &out)
		if out.ContactsMerged != 1 || out.CrewEntriesUpdated != 1 || out.FlightsUpdated != 1 || out.SignedFlightsSkipped != 0 || out.DryRun != dryRun {
			t.Errorf("dryRun=%v: result = %+v", dryRun, out)
		}
		return out
	}

	run(true)
	if got := listContacts(t, c); len(got) != 2 {
		t.Fatalf("contacts after the preview = %d, want 2", len(got))
	}

	res := run(false)
	if res.Contact.ID != full.ID || res.Contact.Email == nil || *res.Contact.Email != "hans@example.com" ||
		res.Contact.Phone == nil || *res.Contact.Phone != "+49 170 1" {
		t.Errorf("merged contact = %+v", res.Contact)
	}
	if got := listContacts(t, c); len(got) != 1 || got[0].ID != full.ID {
		t.Errorf("contacts after the merge = %+v", got)
	}
	crew := flightCrew(t, c, first)
	if len(crew) != 1 || crew[0]["name"] != "Hans Meier" || crew[0]["contactId"] != full.ID {
		t.Errorf("crew after the merge = %+v", crew)
	}

	// The source is gone.
	assertStatus(t, c.POST(path, map[string]interface{}{"sourceIds": []string{short.ID}}), 404)
}

// TestContactMergeRejections covers each refused request and its message.
func TestContactMergeRejections(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("cnt-merge-bad"), "SecurePass123!", "MergeBad")
	target := createContact(t, c, map[string]interface{}{"name": "Hans Meier"})
	source := createContact(t, c, map[string]interface{}{"name": "Meier"})

	other := NewE2EClient(t)
	registerAndLogin(t, other, uniqueEmail("cnt-merge-other"), "SecurePass123!", "MergeOther")
	foreign := createContact(t, other, map[string]interface{}{"name": "Meier"})

	const unknown = "00000000-0000-4000-8000-000000000000"
	tests := []struct {
		name    string
		target  string
		sources []string
		status  int
		message string
	}{
		{"itself", target.ID, []string{source.ID, target.ID}, 400, "into itself"},
		{"no sources", target.ID, []string{}, 400, "between 1 and"},
		{"unknown source", target.ID, []string{source.ID, unknown}, 404, "not found"},
		{"unknown target", unknown, []string{source.ID}, 404, "not found"},
		{"foreign source", target.ID, []string{foreign.ID}, 404, "not found"},
		{"foreign target", foreign.ID, []string{source.ID}, 404, "not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := c.POST("/contacts/"+tt.target+"/merge", map[string]interface{}{"sourceIds": tt.sources})
			assertStatus(t, r, tt.status)
			if !strings.Contains(string(r.Body), tt.message) {
				t.Errorf("body = %s, want it to mention %q", r.Body, tt.message)
			}
		})
	}
	if got := listContacts(t, c); len(got) != 2 {
		t.Errorf("contacts = %d, want both to survive", len(got))
	}
}

// TestContactMergeSuggestions covers likely duplicates being offered until
// they are merged, and only to their owner.
func TestContactMergeSuggestions(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("cnt-suggest"), "SecurePass123!", "Suggest")
	full := createContact(t, c, map[string]interface{}{"name": "Hans Meier"})
	short := createContact(t, c, map[string]interface{}{"name": "H. Meier"})
	createContact(t, c, map[string]interface{}{"name": "Eva Roth"})

	suggestions := func(c *E2EClient) []map[string]interface{} {
		t.Helper()
		r := c.GET("/contacts/merge-suggestions")
		requireStatus(t, r, 200)
		var out []map[string]interface{}
		r.MustJSON(t, &out)
		if out == nil {
			t.Error("suggestions are null, want an array")
		}
		return out
	}
	id := func(v interface{}) interface{} { return v.(map[string]interface{})["id"] }

	got := suggestions(c)
	if len(got) != 1 || got[0]["reason"] != "initial" || id(got[0]["target"]) != full.ID || id(got[0]["source"]) != short.ID {
		t.Fatalf("suggestions = %+v", got)
	}

	other := NewE2EClient(t)
	registerAndLogin(t, other, uniqueEmail("cnt-suggest-other"), "SecurePass123!", "SuggestOther")
	if got := suggestions(other); len(got) != 0 {
		t.Errorf("another user sees %+v", got)
	}

	requireStatus(t, c.POST("/contacts/"+full.ID+"/merge", map[string]interface{}{"sourceIds": []string{short.ID}}), 200)
	if got := suggestions(c); len(got) != 0 {
		t.Errorf("suggestions after the merge = %+v", got)
	}
}
