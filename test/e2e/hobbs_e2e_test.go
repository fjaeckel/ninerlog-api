//go:build e2e

package e2e_test

import (
	"encoding/json"
	"testing"
)

func TestHobbsFlightLogging(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("hobbs"), "SecurePass123!", "Hobbs Pilot")
	read := func(id string) map[string]interface{} {
		t.Helper()
		r := c.GET("/flights/" + id)
		requireStatus(t, r, 200)
		var f map[string]interface{}
		r.MustJSON(t, &f)
		return f
	}
	block := map[string]interface{}{"date": today(), "aircraftReg": "N12345", "aircraftType": "C172", "departureIcao": "EDDF", "arrivalIcao": "EDDM", "offBlockTime": "08:00", "onBlockTime": "10:00", "landings": 1}
	r := c.POST("/flights", block)
	requireStatus(t, r, 201)
	var old map[string]interface{}
	r.MustJSON(t, &old)
	oldID := old["id"].(string)
	requireStatus(t, c.PUT("/flights/"+oldID, map[string]interface{}{"totalTime": 83}), 200)
	requireStatus(t, c.PATCH("/users/me", map[string]interface{}{"defaultFlightTimeMethod": "hobbs"}), 200)
	r = c.GET("/users/me")
	requireStatus(t, r, 200)
	var profile map[string]interface{}
	r.MustJSON(t, &profile)
	assertStr(t, "preference", profile["defaultFlightTimeMethod"], "hobbs")
	assertInt(t, "H1 historical total", gi(read(oldID), "totalTime"), 83)
	block["picTime"], block["dualTime"] = 1, 1
	legacy := c.POST("/flights", block)
	requireStatus(t, legacy, 201)
	var legacyFlight map[string]interface{}
	legacy.MustJSON(t, &legacyFlight)
	legacyID := legacyFlight["id"].(string)
	assertStr(t, "legacy blocks win over preference", legacyFlight["flightTimeMethod"], "block")
	assertInt(t, "echoed PIC ignored on create", gi(read(legacyID), "picTime"), 120)
	requireStatus(t, c.PUT("/flights/"+legacyID, map[string]interface{}{"picTime": 1, "dualTime": 1, "onBlockTime": "11:00"}), 200)
	assertInt(t, "echoed PIC ignored on update", gi(read(legacyID), "picTime"), 180)
	assertInt(t, "echoed dual ignored on update", gi(read(legacyID), "dualTime"), 0)
	hobbs := map[string]interface{}{"date": today(), "aircraftReg": "N12345", "aircraftType": "C172", "departureIcao": "EDDF", "arrivalIcao": "EDDM", "hobbsStartTenths": 15234, "hobbsEndTenths": 15247, "landings": 1}
	r = c.POST("/flights", hobbs)
	requireStatus(t, r, 201)
	var f map[string]interface{}
	r.MustJSON(t, &f)
	id := f["id"].(string)
	assertStr(t, "saved method", f["flightTimeMethod"], "hobbs")
	assertInt(t, "total", gi(f, "totalTime"), 78)
	assertInt(t, "PIC", gi(f, "picTime"), 78)
	requireStatus(t, c.PUT("/flights/"+id, map[string]interface{}{"offBlockTime": "08:00", "onBlockTime": "11:00", "totalTime": 78}), 200)
	assertInt(t, "timestamps cannot override Hobbs", gi(read(id), "totalTime"), 78)
	requireStatus(t, c.PATCH("/users/me", map[string]interface{}{"defaultFlightTimeMethod": "block"}), 200)
	assertStr(t, "saved method unaffected", read(id)["flightTimeMethod"], "hobbs")
	requireStatus(t, c.POST("/flights/recalculate", map[string]interface{}{}), 200)
	assertInt(t, "H1 manual total survives recalc", gi(read(oldID), "totalTime"), 83)
	assertInt(t, "Hobbs total survives recalc", gi(read(id), "totalTime"), 78)
	hobbs["flightTimeMethod"] = "hobbs"
	hobbs["hobbsEndTenths"] = 15233
	requireStatus(t, c.POST("/flights", hobbs), 400)
	hobbs["hobbsEndTenths"] = 1523.4
	requireStatus(t, c.POST("/flights", hobbs), 400)
	requireStatus(t, c.PUT("/flights/"+id, map[string]interface{}{"flightTimeMethod": "block"}), 200)
	f = read(id)
	assertInt(t, "per-flight block override", gi(f, "totalTime"), 180)
	assertStr(t, "block method", f["flightTimeMethod"], "block")
}

func TestManualFlightIndependentCredits(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("manualcredit"), "SecurePass123!", "Manual Pilot")
	requireStatus(t, c.PATCH("/users/me", map[string]interface{}{"defaultFlightTimeMethod": "manual"}), 200)
	split := map[string]interface{}{"date": today(), "aircraftReg": "N483MC", "aircraftType": "C172", "departureIcao": "KORD", "arrivalIcao": "KORD", "landings": 1, "manualTotalTime": 75, "overridePicTime": 30, "overrideDualTime": 45}
	requireStatus(t, c.POST("/flights", split), 201)
	split["manualTotalTime"], split["overrideDualTime"] = 90, 90
	split["overridePicTime"] = 66
	requireStatus(t, c.POST("/flights", split), 400)
	instructor := []map[string]interface{}{{"name": "Jane Instructor", "role": "Instructor"}}
	r := c.POST("/flights", map[string]interface{}{"date": today(), "aircraftReg": "N483MC", "aircraftType": "C172", "departureIcao": "KORD", "arrivalIcao": "KORD", "landings": 1, "manualTotalTime": 90, "overridePicTime": 66, "overrideDualTime": 90, "simulatedInstrumentTime": 30, "isPic": true, "crewMembers": instructor})
	requireStatus(t, r, 201)
	var f map[string]interface{}
	r.MustJSON(t, &f)
	id := f["id"].(string)
	assertStr(t, "method", f["flightTimeMethod"], "manual")
	assertInt(t, "total", gi(f, "totalTime"), 90)
	assertInt(t, "PIC", gi(f, "picTime"), 66)
	assertInt(t, "dual", gi(f, "dualTime"), 90)
	assertInt(t, "instrument", gi(f, "simulatedInstrumentTime"), 30)
	assertInt(t, "solo", gi(f, "soloTime"), 0)
	requireStatus(t, c.POST("/flights/recalculate", map[string]interface{}{}), 200)
	r = c.GET("/flights/" + id)
	requireStatus(t, r, 200)
	r.MustJSON(t, &f)
	assertInt(t, "saved PIC after recalc", gi(f, "picTime"), 66)
	assertInt(t, "saved dual after recalc", gi(f, "dualTime"), 90)
	requireStatus(t, c.PUT("/flights/"+id, map[string]interface{}{"offBlockTime": "08:00", "onBlockTime": "12:00"}), 200)
	r = c.GET("/flights/" + id)
	requireStatus(t, r, 200)
	r.MustJSON(t, &f)
	assertInt(t, "manual overrides clocks", gi(f, "totalTime"), 90)
	requireStatus(t, c.PUT("/flights/"+id, map[string]interface{}{"overridePicTime": 91}), 400)
	requireStatus(t, c.PUT("/flights/"+id, map[string]interface{}{"overridePicTime": 0, "overrideDualTime": nil}), 200)
	r = c.GET("/flights/" + id)
	requireStatus(t, r, 200)
	r.MustJSON(t, &f)
	assertInt(t, "explicit zero PIC", gi(f, "picTime"), 0)
	assertInt(t, "automatic dual", gi(f, "dualTime"), 90)
}

func TestHobbsUpdateCompatibility(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("hobbscompat"), "SecurePass123!", "Compat Pilot")
	read := func(id string) map[string]interface{} {
		t.Helper()
		r := c.GET("/flights/" + id)
		requireStatus(t, r, 200)
		var f map[string]interface{}
		r.MustJSON(t, &f)
		return f
	}
	create := func(body map[string]interface{}) string {
		t.Helper()
		r := c.POST("/flights", body)
		requireStatus(t, r, 201)
		var f map[string]interface{}
		r.MustJSON(t, &f)
		return f["id"].(string)
	}
	base := func() map[string]interface{} {
		return map[string]interface{}{"date": today(), "aircraftReg": "N12345", "aircraftType": "C172", "departureIcao": "EDDF", "arrivalIcao": "EDDM", "landings": 1}
	}

	hobbs := base()
	hobbs["flightTimeMethod"], hobbs["hobbsStartTenths"], hobbs["hobbsEndTenths"] = "hobbs", 15234, 15247
	hobbs["offBlockTime"], hobbs["onBlockTime"] = "08:00", "10:00"
	hobbsID := create(hobbs)
	requireStatus(t, c.PUT("/flights/"+hobbsID, map[string]interface{}{"totalTime": 90}), 200)
	f := read(hobbsID)
	assertInt(t, "Hobbs totalTime edit is entered", gi(f, "totalTime"), 90)
	assertInt(t, "entered total stored", gi(f, "manualTotalTime"), 90)
	assertStr(t, "Hobbs method kept", f["flightTimeMethod"], "hobbs")
	assertInt(t, "Hobbs end kept", gi(f, "hobbsEndTenths"), 15247)

	entered := base()
	entered["flightTimeMethod"], entered["manualTotalTime"] = "manual", 90
	enteredID := create(entered)
	requireStatus(t, c.PUT("/flights/"+enteredID, map[string]interface{}{"totalTime": 100}), 200)
	assertInt(t, "entered totalTime edit", gi(read(enteredID), "totalTime"), 100)

	echo := read(enteredID)
	delete(echo, "id")
	if dbg, err := json.Marshal(echo); err == nil {
		t.Logf("ZZDEBUG echo: %s", dbg)
	}
	requireStatus(t, c.PUT("/flights/"+enteredID, echo), 200)
	assertInt(t, "full echo keeps the entered total", gi(read(enteredID), "manualTotalTime"), 100)
	requireStatus(t, c.PUT("/flights/"+enteredID, map[string]interface{}{"manualTotalTime": 80, "totalTime": 95}), 400)
	requireStatus(t, c.PUT("/flights/"+enteredID, map[string]interface{}{"manualTotalTime": 80, "totalTime": 100}), 200)
	assertInt(t, "new entered total with echoed totalTime", gi(read(enteredID), "totalTime"), 80)

	clocks := base()
	clocks["flightTimeMethod"], clocks["hobbsStartTenths"], clocks["hobbsEndTenths"] = "hobbs", 15234, 15247
	clocks["offBlockTime"], clocks["onBlockTime"] = "08:00", "10:00"
	clocksID := create(clocks)
	requireStatus(t, c.PUT("/flights/"+clocksID, map[string]interface{}{"offBlockTime": nil, "onBlockTime": nil}), 200)
	f = read(clocksID)
	if f["offBlockTime"] != nil || f["onBlockTime"] != nil {
		t.Fatalf("clocks not cleared: %v %v", f["offBlockTime"], f["onBlockTime"])
	}
	assertInt(t, "Hobbs total after clearing clocks", gi(f, "totalTime"), 78)
	requireStatus(t, c.PUT("/flights/"+clocksID, map[string]interface{}{"departureTime": "08:10"}), 200)
	requireStatus(t, c.PUT("/flights/"+clocksID, map[string]interface{}{"departureTime": nil, "hobbsEndTenths": 15249}), 400)
	requireStatus(t, c.PUT("/flights/"+clocksID, map[string]interface{}{"departureTime": nil, "hobbsEndTenths": 15249, "clockTimePolicy": "recalculate"}), 200)
}

func TestZZEchoBlock(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("zzecho"), "SecurePass123!", "Echo Pilot")
	r := c.POST("/flights", map[string]interface{}{"date": today(), "aircraftReg": "N12345", "aircraftType": "C172", "departureIcao": "EDDF", "arrivalIcao": "EDDM", "landings": 1, "offBlockTime": "08:00", "onBlockTime": "09:40"})
	requireStatus(t, r, 201)
	var f map[string]interface{}
	r.MustJSON(t, &f)
	id := f["id"].(string)
	g := c.GET("/flights/" + id)
	var echo map[string]interface{}
	g.MustJSON(t, &echo)
	delete(echo, "id")
	p := c.PUT("/flights/"+id, echo)
	t.Logf("ZZBLOCK status %d body %s", p.StatusCode, string(p.Body))
}
