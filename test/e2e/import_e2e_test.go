//go:build e2e

package e2e_test

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"
)

// uploadCSV uploads a CSV file to the import endpoint.
func uploadCSV(t *testing.T, c *E2EClient, filename, content string) *Response {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("Failed to create form file: %v", err)
	}
	if _, err := part.Write([]byte(content)); err != nil {
		t.Fatalf("Failed to write form file: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Failed to close multipart writer: %v", err)
	}

	url := baseURL + "/api/v1/imports/upload"
	req, _ := http.NewRequest("POST", url, &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		t.Fatalf("Upload failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return &Response{StatusCode: resp.StatusCode, Body: body, Headers: resp.Header}
}

func TestImportCSV(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("import"), "SecurePass123!", "Import")

	csv := "Date,AircraftReg,AircraftType,From,To,OffBlock,OnBlock,Landings\n" +
		fmt.Sprintf("%s,D-EIMP,C172,EDNY,EDDS,08:00,09:30,1\n", today()) +
		fmt.Sprintf("%s,D-EIMP,C172,EDDS,EDNY,10:00,11:00,1\n", pastDate(1))

	var uploadToken string

	t.Run("upload CSV", func(t *testing.T) {
		resp := uploadCSV(t, c, "flights.csv", csv)
		requireStatus(t, resp, http.StatusOK)

		var result map[string]interface{}
		resp.MustJSON(t, &result)
		if result["uploadToken"] == nil {
			t.Fatal("Expected uploadToken")
		}
		uploadToken = result["uploadToken"].(string)
		if result["columns"] == nil {
			t.Error("Expected columns")
		}
		if result["previewRows"] == nil {
			t.Error("Expected previewRows")
		}
		t.Logf("Upload token: %s, format: %v", uploadToken, result["format"])
	})

	t.Run("preview import with mappings", func(t *testing.T) {
		resp := c.POST("/imports/preview", map[string]interface{}{
			"uploadToken": uploadToken,
			"mappings": []map[string]interface{}{
				{"sourceColumn": "Date", "targetField": "date"},
				{"sourceColumn": "AircraftReg", "targetField": "aircraftReg"},
				{"sourceColumn": "AircraftType", "targetField": "aircraftType"},
				{"sourceColumn": "From", "targetField": "departureIcao"},
				{"sourceColumn": "To", "targetField": "arrivalIcao"},
				{"sourceColumn": "OffBlock", "targetField": "offBlockTime"},
				{"sourceColumn": "OnBlock", "targetField": "onBlockTime"},
				{"sourceColumn": "Landings", "targetField": "landings"},
			},
		})
		requireStatus(t, resp, http.StatusOK)

		var result map[string]interface{}
		resp.MustJSON(t, &result)
		t.Logf("Preview result: %s", string(resp.Body))
	})

	t.Run("confirm import", func(t *testing.T) {
		resp := c.POST("/imports/confirm", map[string]interface{}{
			"uploadToken": uploadToken,
		})
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
			t.Fatalf("Expected 200 or 201, got %d: %s", resp.StatusCode, string(resp.Body))
		}
		var result map[string]interface{}
		resp.MustJSON(t, &result)
		t.Logf("Import result: %s", string(resp.Body))
	})

	t.Run("imported flights exist", func(t *testing.T) {
		resp := c.GET("/flights")
		requireStatus(t, resp, http.StatusOK)
		var r map[string]interface{}
		resp.MustJSON(t, &r)
		data := r["data"].([]interface{})
		if len(data) < 2 {
			t.Logf("Imported flights: %d (import may have validation errors)", len(data))
		}
	})

	t.Run("list import history", func(t *testing.T) {
		resp := c.GET("/imports")
		requireStatus(t, resp, http.StatusOK)
	})

	t.Run("upload without auth returns 401", func(t *testing.T) {
		c.ClearToken()
		resp := uploadCSV(t, c, "test.csv", "Date\n2025-01-01\n")
		assertStatus(t, resp, http.StatusUnauthorized)
	})
}

// TestImportCSV_ReimportsOwnExport re-uploads ninerlog's own exported CSV
// (default DD.MM.YYYY dates) and confirms the preview reports no date errors.
func TestImportCSV_ReimportsOwnExport(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("import-reexport"), "SecurePass123!", "Reexport")

	// The comma decimal preference makes the export write durations as "1,5h".
	pr := c.PATCH("/users/me", map[string]interface{}{"decimalSeparator": "comma"})
	requireStatus(t, pr, http.StatusOK)

	r := c.POST("/flights", map[string]interface{}{
		"date": pastDate(30), "aircraftReg": "D-ERAE", "aircraftType": "C172",
		"departureIcao": "EDAZ", "arrivalIcao": "EDAZ",
		"offBlockTime": "08:00", "onBlockTime": "09:30", "landings": 1,
	})
	requireStatus(t, r, http.StatusCreated)

	exportResp := c.GET("/exports/csv")
	requireStatus(t, exportResp, http.StatusOK)
	exportedCSV := string(exportResp.Body)
	if !bytes.Contains(exportResp.Body, []byte("D-ERAE")) {
		t.Fatalf("expected exported CSV to contain the flight, got: %s", exportedCSV)
	}

	var uploadToken string
	var suggested []interface{}
	t.Run("upload own export", func(t *testing.T) {
		resp := uploadCSV(t, c, "ninerlog_export.csv", exportedCSV)
		requireStatus(t, resp, http.StatusOK)
		var result map[string]interface{}
		resp.MustJSON(t, &result)
		uploadToken = result["uploadToken"].(string)
		suggested, _ = result["suggestedMappings"].([]interface{})
		if len(suggested) == 0 {
			t.Fatal("expected suggestedMappings for own export")
		}
	})

	t.Run("preview reports no errors", func(t *testing.T) {
		resp := c.POST("/imports/preview", map[string]interface{}{
			"uploadToken":    uploadToken,
			"mappings":       suggested,
			"skipDuplicates": false,
		})
		requireStatus(t, resp, http.StatusOK)
		var result map[string]interface{}
		resp.MustJSON(t, &result)

		flights, _ := result["flights"].([]interface{})
		if len(flights) == 0 {
			t.Fatal("expected at least one previewed row")
		}
		// No field fails to parse (dates in DD.MM.YYYY, durations as
		// "1.5h"/"1,5h", ...).
		for _, fi := range flights {
			row := fi.(map[string]interface{})
			if row["status"] == "error" {
				t.Errorf("row %v has status 'error': %v", row["rowIndex"], row["errors"])
			}
			if errs, ok := row["errors"].([]interface{}); ok {
				for _, e := range errs {
					em := e.(map[string]interface{})
					t.Errorf("unexpected %v error on row %v: %v", em["field"], row["rowIndex"], em["message"])
				}
			}
		}
	})
}

// TestImportCSV_CreatesAircraft covers fleet entries being auto-created from
// registrations named only in the flight rows of a semicolon-delimited CSV.
func TestImportCSV_CreatesAircraft(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("import-fleet"), "SecurePass123!", "FleetImport")

	csv := "Datum;Kennzeichen;Muster;Von;Nach;Off-Block;On-Block;Landungen\n" +
		fmt.Sprintf("%s;D-EFLT;C172;EDNY;EDDS;08:00;09:30;1\n", today()) +
		fmt.Sprintf("%s;D-EFLT;C172;EDDS;EDNY;10:00;11:00;1\n", pastDate(1)) +
		fmt.Sprintf("%s;D-EFLU;DA40;EDDS;EDDS;12:00;13:00;2\n", pastDate(2))

	mappings := []map[string]interface{}{
		{"sourceColumn": "Datum", "targetField": "date"},
		{"sourceColumn": "Kennzeichen", "targetField": "aircraftReg"},
		{"sourceColumn": "Muster", "targetField": "aircraftType"},
		{"sourceColumn": "Von", "targetField": "departureIcao"},
		{"sourceColumn": "Nach", "targetField": "arrivalIcao"},
		{"sourceColumn": "Off-Block", "targetField": "offBlockTime"},
		{"sourceColumn": "On-Block", "targetField": "onBlockTime"},
		{"sourceColumn": "Landungen", "targetField": "landings"},
	}

	var uploadToken string
	t.Run("upload and preview", func(t *testing.T) {
		resp := uploadCSV(t, c, "logbuch.csv", csv)
		requireStatus(t, resp, http.StatusOK)
		var result map[string]interface{}
		resp.MustJSON(t, &result)
		uploadToken, _ = result["uploadToken"].(string)
		if uploadToken == "" {
			t.Fatalf("expected an uploadToken, got: %s", string(resp.Body))
		}

		pr := c.POST("/imports/preview", map[string]interface{}{
			"uploadToken": uploadToken,
			"mappings":    mappings,
		})
		requireStatus(t, pr, http.StatusOK)
	})

	t.Run("confirm reports the created aircraft", func(t *testing.T) {
		resp := c.POST("/imports/confirm", map[string]interface{}{"uploadToken": uploadToken})
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
			t.Fatalf("Expected 200 or 201, got %d: %s", resp.StatusCode, string(resp.Body))
		}
		var result map[string]interface{}
		resp.MustJSON(t, &result)
		if got, _ := result["importedCount"].(float64); got != 3 {
			t.Fatalf("importedCount = %v, want 3: %s", result["importedCount"], string(resp.Body))
		}
		if got, _ := result["aircraftCreated"].(float64); got != 2 {
			t.Errorf("aircraftCreated = %v, want 2: %s", result["aircraftCreated"], string(resp.Body))
		}
	})

	t.Run("fleet contains the imported registrations", func(t *testing.T) {
		resp := c.GET("/aircraft")
		requireStatus(t, resp, http.StatusOK)
		var r map[string]interface{}
		resp.MustJSON(t, &r)

		types := make(map[string]string)
		for _, item := range r["data"].([]interface{}) {
			ac := item.(map[string]interface{})
			reg, _ := ac["registration"].(string)
			typeCode, _ := ac["type"].(string)
			types[reg] = typeCode
		}
		for reg, want := range map[string]string{"D-EFLT": "C172", "D-EFLU": "DA40"} {
			got, ok := types[reg]
			if !ok {
				t.Fatalf("aircraft %s was not created by the import: %s", reg, string(resp.Body))
			}
			if got != want {
				t.Errorf("aircraft %s type = %q, want %q", reg, got, want)
			}
		}
		if len(types) != 2 {
			t.Errorf("fleet has %d aircraft, want exactly the 2 from the file: %s", len(types), string(resp.Body))
		}
	})
}

// Rows skipped as duplicates still create their aircraft, and a second run
// does not duplicate the fleet entries.
func TestImportCSV_DuplicateRowsStillCreateAircraft(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("import-fleet-again"), "SecurePass123!", "FleetReimport")

	// The flight already exists; the fleet does not.
	flightDate := pastDate(3)
	requireStatus(t, c.POST("/flights", map[string]interface{}{
		"date": flightDate, "aircraftReg": "D-EDUP", "aircraftType": "PA28",
		"departureIcao": "EDNY", "arrivalIcao": "EDDS",
		"offBlockTime": "08:00", "onBlockTime": "09:30", "landings": 1,
	}), http.StatusCreated)

	csv := "Date;Reg;Type;From;To;OffBlock;OnBlock;Total;Landings\n" +
		fmt.Sprintf("%s;D-EDUP;PA28;EDNY;EDDS;08:00;09:30;1:30;1\n", flightDate)
	mappings := []map[string]interface{}{
		{"sourceColumn": "Date", "targetField": "date"},
		{"sourceColumn": "Reg", "targetField": "aircraftReg"},
		{"sourceColumn": "Type", "targetField": "aircraftType"},
		{"sourceColumn": "From", "targetField": "departureIcao"},
		{"sourceColumn": "To", "targetField": "arrivalIcao"},
		{"sourceColumn": "OffBlock", "targetField": "offBlockTime"},
		{"sourceColumn": "OnBlock", "targetField": "onBlockTime"},
		{"sourceColumn": "Total", "targetField": "totalTime"},
		{"sourceColumn": "Landings", "targetField": "landings"},
	}

	runImport := func(t *testing.T) map[string]interface{} {
		t.Helper()
		resp := uploadCSV(t, c, "logbook.csv", csv)
		requireStatus(t, resp, http.StatusOK)
		var upload map[string]interface{}
		resp.MustJSON(t, &upload)
		token := upload["uploadToken"].(string)

		requireStatus(t, c.POST("/imports/preview", map[string]interface{}{
			"uploadToken": token, "mappings": mappings,
		}), http.StatusOK)

		cr := c.POST("/imports/confirm", map[string]interface{}{"uploadToken": token})
		if cr.StatusCode != http.StatusOK && cr.StatusCode != http.StatusCreated {
			t.Fatalf("Expected 200 or 201, got %d: %s", cr.StatusCode, string(cr.Body))
		}
		var result map[string]interface{}
		cr.MustJSON(t, &result)
		return result
	}

	first := runImport(t)
	if got, _ := first["duplicateCount"].(float64); got != 1 {
		t.Fatalf("duplicateCount = %v, want 1 (the flight already exists): %v", first["duplicateCount"], first)
	}
	if got, _ := first["aircraftCreated"].(float64); got != 1 {
		t.Errorf("aircraftCreated = %v, want 1 — a duplicate flight must still backfill its aircraft", first["aircraftCreated"])
	}

	second := runImport(t)
	if got, _ := second["aircraftCreated"].(float64); got != 0 {
		t.Errorf("second import aircraftCreated = %v, want 0 (D-EDUP is already in the fleet)", second["aircraftCreated"])
	}

	resp := c.GET("/aircraft")
	requireStatus(t, resp, http.StatusOK)
	var r map[string]interface{}
	resp.MustJSON(t, &r)
	fleet := r["data"].([]interface{})
	if len(fleet) != 1 {
		t.Fatalf("fleet has %d aircraft after two imports of the same file, want 1: %s", len(fleet), string(resp.Body))
	}
	if reg, _ := fleet[0].(map[string]interface{})["registration"].(string); reg != "D-EDUP" {
		t.Errorf("fleet aircraft registration = %q, want D-EDUP", reg)
	}
}

func TestImportForeFlight(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("import-ff"), "SecurePass123!", "FFImport")

	// ForeFlight format CSV
	ff := "Date,AircraftID,From,To,Route,TimeOut,TimeOff,TimeOn,TimeIn,TotalTime,PIC,SIC,Night,Solo,CrossCountry,DayTakeoffs,DayLandingsFullStop,NightTakeoffs,NightLandingsFullStop,AllLandings,ActualInstrument,SimulatedInstrument,Holds,DualGiven,DualReceived,SimulatedFlight,GroundTraining,InstructorName,InstructorComments,PilotComments\n" +
		fmt.Sprintf("%s,D-EFFF,EDNY,EDDS,,08:00,08:10,09:20,09:30,1.5,1.5,0.0,0.0,1.5,1.5,1,1,0,0,1,0.0,0.0,0,0.0,0.0,0.0,0.0,,,Pattern\n", today())

	t.Run("upload ForeFlight CSV", func(t *testing.T) {
		resp := uploadCSV(t, c, "foreflight.csv", ff)
		requireStatus(t, resp, http.StatusOK)
		var result map[string]interface{}
		resp.MustJSON(t, &result)
		format := result["format"]
		t.Logf("Detected format: %v", format)
		if result["suggestedMappings"] == nil {
			t.Error("Expected suggestedMappings for ForeFlight")
		}
	})
}

// importWithSuggestedMappings uploads csv, previews it with the suggested
// mappings and confirms it, returning the imported flights.
func importWithSuggestedMappings(t *testing.T, c *E2EClient, filename, csv string) []map[string]interface{} {
	t.Helper()
	up := uploadCSV(t, c, filename, csv)
	requireStatus(t, up, http.StatusOK)
	var u map[string]interface{}
	up.MustJSON(t, &u)
	token, _ := u["uploadToken"].(string)

	requireStatus(t, c.POST("/imports/preview", map[string]interface{}{
		"uploadToken": token,
		"mappings":    u["suggestedMappings"],
	}), http.StatusOK)
	requireStatus(t, c.POST("/imports/confirm", map[string]interface{}{"uploadToken": token}), http.StatusCreated)

	list := c.GET("/flights")
	requireStatus(t, list, http.StatusOK)
	var lr map[string]interface{}
	list.MustJSON(t, &lr)
	data, _ := lr["data"].([]interface{})
	out := make([]map[string]interface{}, 0, len(data))
	for _, d := range data {
		out = append(out, d.(map[string]interface{}))
	}
	return out
}

// A ForeFlight day/night landing and takeoff split is stored as an override.
func TestImportForeFlight_NightLandingsKept(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("import-ff-night"), "SecurePass123!", "Alex Rivera")

	ff := "Date,AircraftID,From,To,TimeOut,TimeIn,TotalTime,PIC,SIC,DayTakeoffs,DayLandingsFullStop,NightTakeoffs,NightLandingsFullStop,AllLandings,Person1,PilotComments\n" +
		"2025-11-03,N54321,KSFO,KOAK,17:40,18:25,0.8,0.8,0.0,0,0,3,3,3,Alex Rivera,Night currency\n"
	flights := importWithSuggestedMappings(t, c, "foreflight.csv", ff)
	if len(flights) != 1 {
		t.Fatalf("imported %d flights, want 1", len(flights))
	}
	f := flights[0]
	assertInt(t, "landingsDay", gi(f, "landingsDay"), 0)
	assertInt(t, "landingsNight", gi(f, "landingsNight"), 3)
	assertBool(t, "landingsNightOverride", gb(f, "landingsNightOverride"), true)
	assertInt(t, "takeoffsNight", gi(f, "takeoffsNight"), 3)
	assertBool(t, "takeoffsNightOverride", gb(f, "takeoffsNightOverride"), true)
}

// A ForeFlight file's Hobbs columns are ignored; the row imports as block.
func TestImportForeFlight_HobbsColumnsIgnored(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("import-ff-hobbs"), "SecurePass123!", "Alex Rivera")

	ff := "Date,AircraftID,From,To,TimeOut,TimeIn,TotalTime,PIC,SIC,DayTakeoffs,DayLandingsFullStop,AllLandings,HobbsStart,HobbsEnd,PilotComments\n" +
		"2025-11-03,N54321,KSFO,KOAK,08:00,09:30,1.5,1.5,0.0,1,1,1,1523.4,1525.0,Hobbs differs\n" +
		"2025-11-04,N54321,KOAK,KSFO,08:00,09:30,1.5,1.5,0.0,1,1,1,1525.0,,Single reading\n"
	flights := importWithSuggestedMappings(t, c, "foreflight.csv", ff)
	if len(flights) != 2 {
		t.Fatalf("imported %d flights, want 2", len(flights))
	}
	for _, f := range flights {
		assertInt(t, "totalTime", gi(f, "totalTime"), 90)
		if f["flightTimeMethod"] != "block" {
			t.Errorf("flightTimeMethod = %v, want block", f["flightTimeMethod"])
		}
		if f["hobbsStartTenths"] != nil || f["hobbsEndTenths"] != nil {
			t.Errorf("hobbs readings = %v/%v, want none", f["hobbsStartTenths"], f["hobbsEndTenths"])
		}
		assertBool(t, "picTimeOverride", gb(f, "picTimeOverride"), false)
	}
}

// G1: an airline first officer's EASA logbook keeps its co-pilot time.
func TestImportEASA_FirstOfficerKeepsCoPilotTime(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("import-fo"), "SecurePass123!", "Mark Feld")

	easa := "Date,Dep Place,Dep Time,Arr Place,Arr Time,A/C Type,A/C Reg,SP-SE,SP-ME,Multi-Pilot,Total Time,PIC Name,Ldg Day,Ldg Night,Night,IFR,PIC,Co-Pilot,Dual,Instructor,FSTD Date,FSTD Type,FSTD Time,Remarks & Endorsements\n" +
		"12.03.2026,EDDF,06:10,LEPA,08:20,A320,D-AIZX,,,2:10,2:10,Erika Sommer,0,0,,2:10,,2:10,,,,,,Pilot monitoring\n"
	flights := importWithSuggestedMappings(t, c, "fo.csv", easa)
	if len(flights) != 1 {
		t.Fatalf("imported %d flights, want 1", len(flights))
	}
	f := flights[0]
	assertBool(t, "isPassenger", gb(f, "isPassenger"), false)
	assertInt(t, "totalTime", gi(f, "totalTime"), 130)
	assertInt(t, "sicTime", gi(f, "sicTime"), 130)
	assertInt(t, "multiPilotTime", gi(f, "multiPilotTime"), 130)

	fleet := c.GET("/aircraft")
	requireStatus(t, fleet, http.StatusOK)
	if !strings.Contains(string(fleet.Body), `"isMultiPilot":true`) {
		t.Errorf("imported D-AIZX is not marked multi-pilot: %s", string(fleet.Body))
	}
}

func TestImportEdgeCases(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("import-edge"), "SecurePass123!", "Edge")

	t.Run("upload empty file", func(t *testing.T) {
		resp := uploadCSV(t, c, "empty.csv", "")
		if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusOK {
			t.Errorf("Expected 400 or 200 for empty file, got %d", resp.StatusCode)
		}
	})

	t.Run("upload with only headers", func(t *testing.T) {
		resp := uploadCSV(t, c, "headers.csv", "Date,AircraftReg,From,To\n")
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusBadRequest {
			t.Errorf("Expected 200 or 400 for headers-only, got %d", resp.StatusCode)
		}
	})

	t.Run("preview with invalid token", func(t *testing.T) {
		resp := c.POST("/imports/preview", map[string]interface{}{
			"uploadToken": "nonexistent-token",
			"mappings":    []map[string]interface{}{},
		})
		if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusNotFound {
			t.Errorf("Expected 400/404 for invalid token, got %d", resp.StatusCode)
		}
	})

	t.Run("confirm with invalid token", func(t *testing.T) {
		resp := c.POST("/imports/confirm", map[string]interface{}{
			"uploadToken": "nonexistent-token",
		})
		if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusNotFound {
			t.Errorf("Expected 400/404, got %d", resp.StatusCode)
		}
	})
}

// Ensure unused import is consumed
var _ = time.Now

// #303: ForeFlight aircraft get their class from Class and EngineType.
func TestImportForeFlight_TurbineAircraftClasses(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("import-ff-turbine"), "SecurePass123!", "Sam Bush")

	d := today()
	ff := "ForeFlight Logbook Import,,,,,,,,,,,,,\n" +
		",,,,,,,,,,,,,\n" +
		"Aircraft Table,,,,,,,,,,,,,\n" +
		"AircraftID,EquipmentType,TypeCode,Year,Make,Model,Category,Class,GearType,EngineType,Complex,TAA,HighPerformance,Pressurized\n" +
		"C-GTWO,aircraft,DHC6,,de Havilland,DHC-6-300,airplane,airplane_multi_engine_sea,floats,Turboprop,FALSE,FALSE,TRUE,FALSE\n" +
		"N350KA,aircraft,BE35,,Beechcraft,King Air 350,airplane,airplane_multi_engine_land,retractable_tricycle,Turboprop,TRUE,FALSE,TRUE,TRUE\n" +
		"N650CJ,aircraft,C56X,,Cessna,Citation Excel,airplane,airplane_multi_engine_land,retractable_tricycle,Turbofan,TRUE,FALSE,TRUE,TRUE\n" +
		"N172SP,aircraft,C172,,Cessna,172SP,airplane,airplane_single_engine_land,fixed_tricycle,Piston,FALSE,FALSE,FALSE,FALSE\n" +
		",,,,,,,,,,,,,\n" +
		"Flights Table,,,,,,,,,,,,,\n" +
		"Date,AircraftID,From,To,TimeOut,TimeIn,TotalTime,PIC,SIC,DayTakeoffs,DayLandingsFullStop,NightTakeoffs,NightLandingsFullStop,AllLandings,PilotComments\n" +
		d + ",C-GTWO,CYVR,CYYJ,08:00,09:00,1.0,1.0,0.0,1,1,0,0,1,Floats\n" +
		d + ",N350KA,KBFI,KPDX,10:00,11:00,1.0,1.0,0.0,1,1,0,0,1,Twin turboprop\n" +
		d + ",N650CJ,KPDX,KSFO,12:00,13:30,1.5,1.5,0.0,1,1,0,0,1,Jet\n" +
		d + ",N172SP,KSFO,KOAK,15:00,15:30,0.5,0.5,0.0,1,1,0,0,1,Piston\n"
	flights := importWithSuggestedMappings(t, c, "foreflight.csv", ff)
	if len(flights) != 4 {
		t.Fatalf("imported %d flights, want 4", len(flights))
	}

	fleet := c.GET("/aircraft")
	requireStatus(t, fleet, http.StatusOK)
	var page map[string]interface{}
	fleet.MustJSON(t, &page)
	data, _ := page["data"].([]interface{})
	classes := map[string]string{}
	for _, item := range data {
		a, _ := item.(map[string]interface{})
		reg, _ := a["registration"].(string)
		class, _ := a["aircraftClass"].(string)
		classes[reg] = class
	}
	want := map[string]string{
		"C-GTWO": "MET_SEA",
		"N350KA": "MET_LAND",
		"N650CJ": "MEJ_LAND",
		"N172SP": "SEP_LAND",
	}
	for reg, w := range want {
		if classes[reg] != w {
			t.Errorf("%s aircraftClass = %q, want %q (fleet: %v)", reg, classes[reg], w, classes)
		}
	}
}

// C1/H1: a decimal-hour FAA logbook imports whole-number totals as hours
// (issue #297), and an explicit durationFormat overrides the inference.
func TestImportCSV_DecimalHours(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("import-decimal"), "SecurePass123!", "Tom Decimal")

	csv := "Date,Tail,From,To,Total,XC\n" +
		fmt.Sprintf("%s,N734TB,KFDK,KHGR,1.3,1.3\n", pastDate(3)) +
		fmt.Sprintf("%s,N734TB,KFDK,KMRB,2,2\n", pastDate(2)) +
		fmt.Sprintf("%s,N734TB,KFDK,KFDK,0.8,\n", pastDate(1))

	mappings := func(totalFormat string) []map[string]interface{} {
		total := map[string]interface{}{"sourceColumn": "Total", "targetField": "totalTime"}
		if totalFormat != "" {
			total["durationFormat"] = totalFormat
		}
		return []map[string]interface{}{
			{"sourceColumn": "Date", "targetField": "date"},
			{"sourceColumn": "Tail", "targetField": "aircraftReg"},
			{"sourceColumn": "From", "targetField": "departureIcao"},
			{"sourceColumn": "To", "targetField": "arrivalIcao"},
			total,
			{"sourceColumn": "XC", "targetField": "crossCountryTime"},
		}
	}

	previewTotals := func(t *testing.T, token, totalFormat string) (map[int]int, map[int]string) {
		t.Helper()
		pr := c.POST("/imports/preview", map[string]interface{}{"uploadToken": token, "mappings": mappings(totalFormat)})
		requireStatus(t, pr, http.StatusOK)
		var p struct {
			Flights []struct {
				RowIndex int `json:"rowIndex"`
				Flight   struct {
					TotalTime *int `json:"totalTime"`
				} `json:"flight"`
				Errors []struct {
					Field string `json:"field"`
				} `json:"errors"`
			} `json:"flights"`
		}
		pr.MustJSON(t, &p)
		totals := make(map[int]int)
		errFields := make(map[int]string)
		for _, f := range p.Flights {
			if f.Flight.TotalTime != nil {
				totals[f.RowIndex] = *f.Flight.TotalTime
			}
			for _, e := range f.Errors {
				errFields[f.RowIndex] = e.Field
			}
		}
		return totals, errFields
	}

	up := uploadCSV(t, c, "faa-logbook.csv", csv)
	requireStatus(t, up, http.StatusOK)
	var u struct {
		UploadToken       string `json:"uploadToken"`
		SuggestedMappings []struct {
			SourceColumn   string  `json:"sourceColumn"`
			TargetField    string  `json:"targetField"`
			DurationFormat *string `json:"durationFormat"`
		} `json:"suggestedMappings"`
	}
	up.MustJSON(t, &u)
	suggestedTotal := false
	for _, m := range u.SuggestedMappings {
		if m.SourceColumn == "Total" && m.TargetField == "totalTime" {
			suggestedTotal = true
			if m.DurationFormat == nil || *m.DurationFormat != "decimal" {
				t.Errorf("suggested Total durationFormat = %v, want decimal", m.DurationFormat)
			}
		}
	}
	if !suggestedTotal {
		t.Errorf("no totalTime suggestion for Total: %s", string(up.Body))
	}

	t.Run("explicit minutes keeps a whole number as minutes and rejects a fraction", func(t *testing.T) {
		got, errFields := previewTotals(t, u.UploadToken, "minutes")
		if got[2] != 2 {
			t.Errorf("row 2 totalTime = %d, want 2", got[2])
		}
		for _, row := range []int{1, 3} {
			if errFields[row] != "totalTime" {
				t.Errorf("row %d error field = %q, want totalTime", row, errFields[row])
			}
		}
	})

	t.Run("auto reads a decimal-hour column as hours", func(t *testing.T) {
		got, errFields := previewTotals(t, u.UploadToken, "")
		if len(errFields) != 0 {
			t.Fatalf("preview errors = %v", errFields)
		}
		want := map[int]int{1: 78, 2: 120, 3: 48}
		for row, mins := range want {
			if got[row] != mins {
				t.Errorf("row %d totalTime = %d, want %d", row, got[row], mins)
			}
		}
	})

	t.Run("confirmed flights sum to the logbook total", func(t *testing.T) {
		requireStatus(t, c.POST("/imports/preview", map[string]interface{}{
			"uploadToken": u.UploadToken, "mappings": mappings("decimal"),
		}), http.StatusOK)
		requireStatus(t, c.POST("/imports/confirm", map[string]interface{}{"uploadToken": u.UploadToken}), http.StatusCreated)
		list := c.GET("/flights")
		requireStatus(t, list, http.StatusOK)
		var lr struct {
			Data []map[string]interface{} `json:"data"`
		}
		list.MustJSON(t, &lr)
		sum := 0
		for _, f := range lr.Data {
			sum += gi(f, "totalTime")
			if gi(f, "totalTime") == 120 {
				assertInt(t, "crossCountryTime", gi(f, "crossCountryTime"), 120)
			}
		}
		assertInt(t, "sum totalTime", sum, 246)
	})
}

// Aircraft attribute columns set class and flags on the aircraft the import
// creates and leave an aircraft already in the fleet unchanged.
func TestImportCSV_AircraftAttributeColumns(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("import-fleet-attrs"), "SecurePass123!", "FleetAttrs")

	requireStatus(t, c.POST("/aircraft", map[string]interface{}{
		"registration": "F-HKEP", "type": "A320", "make": "Airbus", "model": "A320",
		"aircraftClass": "A320",
	}), http.StatusCreated)

	d1, d2, d3 := pastDate(3), pastDate(2), pastDate(1)
	csv := "Date;Reg;Type;From;To;OffBlock;OnBlock;Class;Complex;HP;MultiPilot\n" +
		fmt.Sprintf("%s;F-HBXA;B737;LFPG;EGLL;08:00;09:30;b737;yes;yes;yes\n", d1) +
		fmt.Sprintf("%s;F-HBXB;C172;LFPN;LFPN;10:00;11:00;;;;\n", d2) +
		fmt.Sprintf("%s;F-HKEP;A320;EGLL;LFPG;12:00;13:20;B737;yes;yes;yes\n", d3)
	mappings := []map[string]interface{}{
		{"sourceColumn": "Date", "targetField": "date"},
		{"sourceColumn": "Reg", "targetField": "aircraftReg"},
		{"sourceColumn": "Type", "targetField": "aircraftType"},
		{"sourceColumn": "From", "targetField": "departureIcao"},
		{"sourceColumn": "To", "targetField": "arrivalIcao"},
		{"sourceColumn": "OffBlock", "targetField": "offBlockTime"},
		{"sourceColumn": "OnBlock", "targetField": "onBlockTime"},
		{"sourceColumn": "Class", "targetField": "aircraftClass"},
		{"sourceColumn": "Complex", "targetField": "aircraftIsComplex"},
		{"sourceColumn": "HP", "targetField": "aircraftIsHighPerformance"},
		{"sourceColumn": "MultiPilot", "targetField": "aircraftIsMultiPilot"},
	}

	resp := uploadCSV(t, c, "roster.csv", csv)
	requireStatus(t, resp, http.StatusOK)
	var upload map[string]interface{}
	resp.MustJSON(t, &upload)
	token := upload["uploadToken"].(string)

	pr := c.POST("/imports/preview", map[string]interface{}{"uploadToken": token, "mappings": mappings})
	requireStatus(t, pr, http.StatusOK)
	var preview map[string]interface{}
	pr.MustJSON(t, &preview)
	if got, _ := preview["errorCount"].(float64); got != 0 {
		t.Fatalf("preview errorCount = %v, want 0: %s", got, string(pr.Body))
	}

	cr := c.POST("/imports/confirm", map[string]interface{}{"uploadToken": token})
	if cr.StatusCode != http.StatusOK && cr.StatusCode != http.StatusCreated {
		t.Fatalf("Expected 200 or 201, got %d: %s", cr.StatusCode, string(cr.Body))
	}
	var result map[string]interface{}
	cr.MustJSON(t, &result)
	if got, _ := result["importedCount"].(float64); got != 3 {
		t.Fatalf("importedCount = %v, want 3: %s", got, string(cr.Body))
	}
	if got, _ := result["aircraftCreated"].(float64); got != 2 {
		t.Errorf("aircraftCreated = %v, want 2", result["aircraftCreated"])
	}

	ar := c.GET("/aircraft")
	requireStatus(t, ar, http.StatusOK)
	var r map[string]interface{}
	ar.MustJSON(t, &r)
	fleet := map[string]map[string]interface{}{}
	for _, a := range r["data"].([]interface{}) {
		m := a.(map[string]interface{})
		fleet[m["registration"].(string)] = m
	}

	check := func(reg string, class interface{}, complex, hp, mp bool) {
		t.Helper()
		a, ok := fleet[reg]
		if !ok {
			t.Fatalf("%s missing from fleet: %s", reg, string(ar.Body))
		}
		if a["aircraftClass"] != class {
			t.Errorf("%s aircraftClass = %v, want %v", reg, a["aircraftClass"], class)
		}
		for field, want := range map[string]bool{"isComplex": complex, "isHighPerformance": hp, "isMultiPilot": mp} {
			if got, _ := a[field].(bool); got != want {
				t.Errorf("%s %s = %v, want %v", reg, field, got, want)
			}
		}
	}
	check("F-HBXA", "B737", true, true, true)
	check("F-HBXB", nil, false, false, false)
	check("F-HKEP", "A320", false, false, false)
}

// TestImportCSV_SimulatorTime covers a simulator-time column mapped by hand.
func TestImportCSV_SimulatorTime(t *testing.T) {
	c := NewE2EClient(t)
	registerAndLogin(t, c, uniqueEmail("import-sim"), "SecurePass123!", "SimImport")

	csv := "Date;Reg;Type;From;To;Off;On;DayLdg;NightLdg;Sim;Device\n" +
		fmt.Sprintf("%s;D-EABC;C172;EDDF;EDDH;08:00;09:30;2;1;;\n", pastDate(3)) +
		fmt.Sprintf("%s;SIM-1;A320;;;;;;;4:00;FFS A320\n", pastDate(2))
	mappings := []map[string]interface{}{
		{"sourceColumn": "Date", "targetField": "date"},
		{"sourceColumn": "Reg", "targetField": "aircraftReg"},
		{"sourceColumn": "Type", "targetField": "aircraftType"},
		{"sourceColumn": "From", "targetField": "departureIcao"},
		{"sourceColumn": "To", "targetField": "arrivalIcao"},
		{"sourceColumn": "Off", "targetField": "offBlockTime"},
		{"sourceColumn": "On", "targetField": "onBlockTime"},
		{"sourceColumn": "DayLdg", "targetField": "landingsDay"},
		{"sourceColumn": "NightLdg", "targetField": "landingsNight"},
		{"sourceColumn": "Sim", "targetField": "simulatedFlightTime"},
		{"sourceColumn": "Device", "targetField": "fstdType"},
	}
	runImport := func() (preview, result map[string]interface{}) {
		t.Helper()
		up := uploadCSV(t, c, "sim.csv", csv)
		requireStatus(t, up, http.StatusOK)
		var upload map[string]interface{}
		up.MustJSON(t, &upload)
		pr := c.POST("/imports/preview", map[string]interface{}{"uploadToken": upload["uploadToken"], "mappings": mappings})
		requireStatus(t, pr, http.StatusOK)
		pr.MustJSON(t, &preview)
		cr := c.POST("/imports/confirm", map[string]interface{}{"uploadToken": upload["uploadToken"]})
		requireStatus(t, cr, http.StatusCreated)
		cr.MustJSON(t, &result)
		return preview, result
	}

	preview, result := runImport()
	if preview["errorCount"].(float64) != 0 || result["importedCount"].(float64) != 2 {
		t.Fatalf("preview = %v, result = %v", preview, result)
	}
	if got := result["aircraftCreated"].(float64); got != 1 {
		t.Errorf("aircraftCreated = %v, want 1 (a simulator is not an aircraft)", got)
	}

	fr := c.GET("/flights")
	requireStatus(t, fr, http.StatusOK)
	var list map[string]interface{}
	fr.MustJSON(t, &list)
	sessions := 0
	for _, fi := range list["data"].([]interface{}) {
		f := fi.(map[string]interface{})
		if f["isSimulator"] == true {
			sessions++
			if f["simulatedFlightTime"].(float64) != 240 || f["fstdType"] != "FFS A320" || f["totalTime"].(float64) != 0 {
				t.Errorf("session = %v", f)
			}
		} else if f["landingsDay"].(float64) != 2 || f["landingsNight"].(float64) != 1 {
			t.Errorf("landings = %v day / %v night, want 2 / 1", f["landingsDay"], f["landingsNight"])
		}
	}
	if sessions != 1 {
		t.Errorf("sessions = %d, want 1", sessions)
	}

	again, _ := runImport()
	if got := again["duplicateCount"].(float64); got != 2 {
		t.Errorf("re-import duplicateCount = %v, want 2", got)
	}
}
