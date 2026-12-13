package handlers

import (
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service/flightcalc"
	"github.com/fjaeckel/ninerlog-api/internal/service/importtemplate"
	"github.com/google/uuid"
)

func simMappings() map[string]generated.ImportColumnMapping {
	out := map[string]generated.ImportColumnMapping{}
	for col, field := range map[string]generated.ImportField{
		"Date": "date", "Reg": "aircraftReg", "Type": "aircraftType",
		"From": "departureIcao", "To": "arrivalIcao", "Total": "totalTime",
		"Off": "offBlockTime", "On": "onBlockTime", "Night": "nightTime",
		"LdgDay": "landingsDay", "SimInst": "simulatedInstrumentTime",
		"Sim": "simulatedFlightTime", "Device": "fstdType",
	} {
		out[col] = generated.ImportColumnMapping{SourceColumn: col, TargetField: field}
	}
	return out
}

func TestMapImportRow_SimulatorTime(t *testing.T) {
	cases := []struct {
		name       string
		row        map[string]string
		wantSim    bool
		wantDevice string
		wantType   string
		wantErr    string
	}{
		{"session without airports", map[string]string{"Type": "A320", "Device": "FFS A320", "Sim": "4:00"}, true, "FFS A320", "A320", ""},
		{"device falls back to aircraft type", map[string]string{"Type": "A320", "Sim": "4:00"}, true, "A320", "A320", ""},
		{"aircraft type falls back to device", map[string]string{"Device": "FNPT II", "Sim": "1:30"}, true, "FNPT II", "FNPT II", ""},
		{"total repeats the sim time", map[string]string{"Type": "A320", "Sim": "4:00", "Total": "4:00"}, true, "A320", "A320", ""},
		{"block times repeat the sim time", map[string]string{"Type": "A320", "Sim": "4:00", "Off": "08:00", "On": "12:00"}, true, "A320", "A320", ""},
		{"no type at all", map[string]string{"Sim": "4:00"}, true, "", "", "fstdType"},
		{"flight time differs", map[string]string{"Type": "C172", "Reg": "D-EABC", "From": "EDDF", "To": "EDDH", "Total": "2:00", "Sim": "1:00"}, false, "FNPT II", "C172", "simulatedFlightTime"},
		{"unreadable sim time", map[string]string{"Type": "A320", "Sim": "abc"}, false, "", "A320", "simulatedFlightTime"},
		{"zero sim time is a flight", map[string]string{"Type": "C172", "Reg": "D-EABC", "From": "EDDF", "To": "EDDH", "Total": "2:00", "Sim": "0:00"}, false, "", "C172", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.row["Date"] = "2026-01-15"
			flight, _, errs := mapImportRow(tc.row, simMappings(), nil, nil)
			if got := isSimulatorCreate(&flight); got != tc.wantSim {
				t.Fatalf("simulator = %v, want %v", got, tc.wantSim)
			}
			if tc.wantSim {
				if safeStr(flight.FstdType) != tc.wantDevice {
					t.Errorf("device = %q, want %q", safeStr(flight.FstdType), tc.wantDevice)
				}
				if flight.AircraftReg != nil || flight.DepartureIcao != nil || flight.OffBlockTime != nil || flight.Landings != nil || flight.TotalTime != nil {
					t.Errorf("session keeps flight fields: %+v", flight)
				}
			}
			if flight.AircraftType != tc.wantType {
				t.Errorf("aircraft type = %q, want %q", flight.AircraftType, tc.wantType)
			}
			found := false
			for _, e := range errs {
				found = found || e.field == tc.wantErr
			}
			if tc.wantErr == "" && len(errs) > 0 || tc.wantErr != "" && !found {
				t.Errorf("errors = %+v, want field %q", errs, tc.wantErr)
			}
		})
	}
}

func TestBuildImportedFlight_SimulatorSession(t *testing.T) {
	flight, extras, errs := mapImportRow(map[string]string{
		"Date": "2026-01-15", "Reg": "SIM-1", "Type": "A320", "Device": "FFS A320",
		"From": "EDDF", "To": "EDDH", "Sim": "4:00", "Night": "1:00", "LdgDay": "3", "SimInst": "2:00",
	}, simMappings(), nil, nil)
	if len(errs) > 0 {
		t.Fatalf("unexpected errors: %+v", errs)
	}
	f := buildImportedFlight(uuid.New(), flight, extras)
	flightcalc.ApplyAutoCalculations(&f, "Tom Pilot", nil)
	if !f.IsSimulator || f.SimulatedFlightTime != 240 || f.TotalTime != 0 || f.SimulatedInstrumentTime != 120 {
		t.Errorf("sim=%v simTime=%d total=%d inst=%d", f.IsSimulator, f.SimulatedFlightTime, f.TotalTime, f.SimulatedInstrumentTime)
	}
	if f.NightTimeOverride || f.LandingsDayOverride || f.AllLandings != 0 {
		t.Errorf("session keeps overrides or landings: %+v", f)
	}
	if !f.IsValid() {
		t.Error("session is not valid")
	}
	if err := f.ValidateTimeDistribution(); err != nil {
		t.Errorf("ValidateTimeDistribution: %v", err)
	}
}

func TestFindDuplicate_SimulatorSession(t *testing.T) {
	device := "FFS A320"
	existing := []*models.Flight{{
		ID: uuid.New(), Date: time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC),
		IsSimulator: true, FSTDType: &device, SimulatedFlightTime: 240,
	}}
	row := map[string]string{"Date": "2026-01-15", "Type": "A320", "Device": "ffs a320", "Sim": "4:00"}
	flight, _, _ := mapImportRow(row, simMappings(), nil, nil)
	if newDuplicateIndex(existing).find(flight) == nil {
		t.Error("same session not found")
	}
	row["Sim"] = "2:00"
	flight, _, _ = mapImportRow(row, simMappings(), nil, nil)
	if newDuplicateIndex(existing).find(flight) != nil {
		t.Error("shorter session reported as duplicate")
	}
}

func TestSuggestNeverUsesSimulatorFields(t *testing.T) {
	headers := []string{"Sim Time", "Sim Type", "FSTD Time", "FSTD Type", "SimulatedFlight", "fstdType", "simulatedFlightTime"}
	for _, tpl := range append(importtemplate.All(), nil) {
		for _, m := range importtemplate.Suggest(tpl, headers) {
			if m.TargetField == importtemplate.FieldSimulatedFlightTime || m.TargetField == importtemplate.FieldFstdType {
				t.Errorf("%q suggested as %s", m.SourceColumn, m.TargetField)
			}
		}
	}
}

func TestFindDuplicate_BlockTimesWithoutTotal(t *testing.T) {
	dep, arr := "EDDF", "EDDH"
	existing := []*models.Flight{{
		ID: uuid.New(), Date: time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC),
		AircraftReg: "D-EABC", DepartureICAO: &dep, ArrivalICAO: &arr, TotalTime: 90,
	}}
	row := map[string]string{"Date": "2026-01-15", "Reg": "D-EABC", "Type": "C172", "From": "EDDF", "To": "EDDH", "Off": "08:00", "On": "09:30"}
	flight, _, _ := mapImportRow(row, simMappings(), nil, nil)
	if newDuplicateIndex(existing).find(flight) == nil {
		t.Error("flight with block times not found")
	}
}
