//go:build e2e

package e2e_test

import (
	"net/http"
	"strings"
	"testing"
)

// TestULPassengerAuthorisation — LuftPersV §84a: Mehmet's UL passenger currency
// needs a recorded passenger authorisation on the licence.
func TestULPassengerAuthorisation(t *testing.T) {
	c := setupCurrencyUser(t, "ul-pax-auth")
	createULAircraftCur(t, c, "D-MXYZ", "THREE_AXIS")
	licID := createLicenseCur(t, c, "DULV", "UL")
	createULRatingCur(t, c, licID, "THREE_AXIS")
	hourFlights(t, c, "D-MXYZ", 3, 5, false)
	path := "/licenses/" + licID + "/privileges"

	pax := func() map[string]interface{} {
		t.Helper()
		pc := findPaxCurByAuth(getCurrencyStatus(t, c), "ULTRALIGHT", "DULV")
		if pc == nil {
			t.Fatal("UL passenger currency not found")
		}
		return pc
	}

	assertStr(t, "dayStatus without", pax()["dayStatus"], "unknown")
	assertStr(t, "messageKey without", pax()["messageKey"], "pax.ul_authorisation_missing")

	resp := c.POST(path, map[string]interface{}{"kind": "UL_PASSENGER_AUTH", "issuedOn": "2022-05-01"})
	requireStatus(t, resp, http.StatusCreated)
	var created map[string]interface{}
	resp.MustJSON(t, &created)
	assertStr(t, "issuedOn", created["issuedOn"], "2022-05-01")
	id := created["id"].(string)

	assertStr(t, "dayStatus with", pax()["dayStatus"], "current")

	t.Run("listed", func(t *testing.T) {
		resp := c.GET(path)
		requireStatus(t, resp, http.StatusOK)
		var list []map[string]interface{}
		resp.MustJSON(t, &list)
		if len(list) != 1 || list[0]["id"] != id {
			t.Errorf("list = %v, want the one privilege", list)
		}
	})

	t.Run("invalid input rejected", func(t *testing.T) {
		for _, body := range []map[string]interface{}{
			{"kind": "HOT_AIR"},
			{"kind": "UL_PASSENGER_AUTH", "issuedOn": "2022-05-02", "expiresOn": "2022-05-01"},
			{"kind": "UL_PASSENGER_AUTH", "notes": strings.Repeat("x", 1001)},
		} {
			requireStatus(t, c.POST(path, body), http.StatusBadRequest)
		}
	})

	t.Run("another user sees nothing", func(t *testing.T) {
		other := setupCurrencyUser(t, "ul-pax-other")
		requireStatus(t, other.GET(path), http.StatusNotFound)
		requireStatus(t, other.POST(path, map[string]interface{}{"kind": "UL_PASSENGER_AUTH"}), http.StatusNotFound)
		requireStatus(t, other.PATCH(path+"/"+id, map[string]interface{}{"notes": "x"}), http.StatusNotFound)
		requireStatus(t, other.DELETE(path+"/"+id), http.StatusNotFound)
	})

	t.Run("backup round trip", func(t *testing.T) {
		resp := c.GET("/users/me/data")
		requireStatus(t, resp, http.StatusOK)
		var payload map[string]interface{}
		resp.MustJSON(t, &payload)
		target := setupCurrencyUser(t, "ul-pax-restore")
		requireStatus(t, target.POST("/users/me/data", payload), http.StatusOK)
		pc := findPaxCurByAuth(getCurrencyStatus(t, target), "ULTRALIGHT", "DULV")
		if pc == nil {
			t.Fatal("UL passenger currency not found after restore")
		}
		assertStr(t, "dayStatus after restore", pc["dayStatus"], "current")
	})

	t.Run("expired no longer counts", func(t *testing.T) {
		requireStatus(t, c.PATCH(path+"/"+id, map[string]interface{}{"expiresOn": pastDate(1)}), http.StatusOK)
		assertStr(t, "dayStatus", pax()["dayStatus"], "unknown")
		requireStatus(t, c.PATCH(path+"/"+id, map[string]interface{}{"expiresOn": nil}), http.StatusOK)
		assertStr(t, "dayStatus", pax()["dayStatus"], "current")
	})

	requireStatus(t, c.DELETE(path+"/"+id), http.StatusNoContent)
	requireStatus(t, c.DELETE(path+"/"+id), http.StatusNotFound)
	assertStr(t, "dayStatus after delete", pax()["dayStatus"], "unknown")
}
