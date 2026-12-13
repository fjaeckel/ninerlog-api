package handlers

import (
	"testing"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service/flightcalc"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func explicitImportMappings(extra map[string]string) map[string]generated.ImportColumnMapping {
	fields := map[string]string{"Date": "date", "Reg": "aircraftReg", "Type": "aircraftType", "Dep": "departureIcao", "Arr": "arrivalIcao", "Out": "offBlockTime", "In": "onBlockTime", "Total": "totalTime"}
	for k, v := range extra {
		fields[k] = v
	}
	out := map[string]generated.ImportColumnMapping{}
	for col, field := range fields {
		out[col] = generated.ImportColumnMapping{SourceColumn: col, TargetField: generated.ImportField(field)}
	}
	return out
}

func explicitImportRow(cells map[string]string) map[string]string {
	row := map[string]string{"Date": "2026-11-14", "Reg": "D-EABC", "Type": "C172", "Dep": "EDDF", "Arr": "EDDF"}
	for k, v := range cells {
		row[k] = v
	}
	return row
}

func errFields(errs []fieldError) []string {
	out := []string{}
	for _, e := range errs {
		out = append(out, e.field)
	}
	return out
}

func TestImportRowFlightTimeBound(t *testing.T) {
	hobbs := explicitImportMappings(map[string]string{"Start": "hobbsStart", "End": "hobbsEnd"})
	entered := explicitImportMappings(map[string]string{"Entered": "manualTotalTime"})
	recorded := explicitImportMappings(nil)
	policy := generated.Recorded
	m := recorded["Total"]
	m.TotalTimePolicy = &policy
	recorded["Total"] = m

	for _, tt := range []struct {
		name     string
		mappings map[string]generated.ImportColumnMapping
		cells    map[string]string
		errField string
		total    int
	}{
		{"hobbs 24:00", hobbs, map[string]string{"Start": "1000.0", "End": "1024.0"}, "", 1440},
		{"hobbs over 24:00", hobbs, map[string]string{"Start": "1000.0", "End": "1024.1"}, "hobbsEnd", 0},
		{"entered 24:00", entered, map[string]string{"Entered": "24:00"}, "", 1440},
		{"entered over 24:00", entered, map[string]string{"Entered": "24:01"}, "manualTotalTime", 0},
		{"recorded policy over 24:00", recorded, map[string]string{"Out": "08:00", "In": "09:00", "Total": "25:00"}, "totalTime", 0},
		{"legacy total column unbounded", recorded, map[string]string{"Total": "30:00"}, "", 1800},
	} {
		t.Run(tt.name, func(t *testing.T) {
			flight, _, errs := mapImportRow(explicitImportRow(tt.cells), tt.mappings, nil, nil)
			if tt.errField == "" {
				require.Empty(t, errs)
				require.Equal(t, tt.total, *flight.TotalTime)
				return
			}
			require.Equal(t, []string{tt.errField}, errFields(errs))
			require.Contains(t, errs[0].message, "exceeds 24:00")
		})
	}
}

func TestImportExplicitCreditCells(t *testing.T) {
	mappings := explicitImportMappings(map[string]string{"PIC Time": "picTime", "Dual Time": "dualTime"})
	for _, tt := range []struct {
		name, pic, dual  string
		override         bool
		wantPIC, wantDua int
	}{
		{"empty cells are not set", "", "", false, 90, 0},
		{"whitespace cells are not set", "  ", " ", false, 90, 0},
		{"zero is an explicit credit", "0", "0:00", true, 0, 0},
		{"duration is an explicit credit", "1:00", "0:30", true, 60, 30},
	} {
		t.Run(tt.name, func(t *testing.T) {
			row := explicitImportRow(map[string]string{"Out": "08:00", "In": "09:30", "PIC Time": tt.pic, "Dual Time": tt.dual})
			mapped, extras, errs := mapImportRow(row, mappings, nil, nil)
			require.Empty(t, errs)
			f := buildImportedFlight(uuid.New(), mapped, extras)
			flightcalc.ApplyAutoCalculations(&f, "Pilot", nil)
			require.Equal(t, models.FlightTimeBlock, f.FlightTimeMethod)
			require.Equal(t, 90, f.TotalTime)
			require.Equal(t, tt.override, f.PICTimeOverride)
			require.Equal(t, tt.override, f.DualTimeOverride)
			require.Equal(t, tt.wantPIC, f.PICTime)
			require.Equal(t, tt.wantDua, f.DualTime)
		})
	}
}
