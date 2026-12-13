package handlers

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service/flightcalc"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// foreFlightRow is a ForeFlight export row with block 08:00-09:30.
func foreFlightRow(overrides map[string]string) map[string]string {
	row := map[string]string{
		"Date": "2026-11-14", "AircraftID": "N12345", "From": "KORD", "To": "KMDW",
		"TimeOut": "08:00", "TimeIn": "09:30", "TotalTime": "1.5", "PIC": "1.5", "AllLandings": "1",
	}
	for k, v := range overrides {
		row[k] = v
	}
	return row
}

func importForeFlightRow(t *testing.T, row map[string]string, mappings map[string]generated.ImportColumnMapping) (models.Flight, []fieldError) {
	t.Helper()
	mapped, extras, errs := mapImportRow(row, mappings, nil, nil)
	f := buildImportedFlight(uuid.New(), mapped, extras)
	flightcalc.ApplyAutoCalculations(&f, "Pilot", nil)
	return f, errs
}

func TestForeFlightHobbsColumnsImportAsBlock(t *testing.T) {
	tpl, _, suggested := detectImportFormat(foreFlightExportColumns)
	require.Equal(t, "FOREFLIGHT_CSV", tpl.ID)
	for _, m := range suggested {
		require.NotContains(t, []string{"hobbsStart", "hobbsEnd"}, string(m.TargetField), m.SourceColumn)
	}
	mappings := toMappingLookup(suggested)

	for name, cells := range map[string]map[string]string{
		"hobbs differs from block": {"HobbsStart": "1523.4", "HobbsEnd": "1525.0"},
		"single reading":           {"HobbsStart": "1523.4"},
		"two-decimal readings":     {"HobbsStart": "1523.45", "HobbsEnd": "1525.02"},
		"meter rollover":           {"HobbsStart": "9999.8", "HobbsEnd": "0001.2"},
	} {
		t.Run(name, func(t *testing.T) {
			f, errs := importForeFlightRow(t, foreFlightRow(cells), mappings)
			require.Empty(t, errs)
			require.Equal(t, models.FlightTimeBlock, f.FlightTimeMethod)
			require.Equal(t, 90, f.TotalTime)
			require.Nil(t, f.HobbsStartTenths)
			require.Nil(t, f.HobbsEndTenths)
			require.Nil(t, f.ManualTotalTime)
			require.False(t, f.PICTimeOverride)
			require.False(t, f.DualTimeOverride)
		})
	}

	t.Run("simulator row with hobbs", func(t *testing.T) {
		row := foreFlightRow(map[string]string{"HobbsStart": "1523.4", "HobbsEnd": "1524.4", "SimulatedFlight": "1.0",
			"TimeOut": "", "TimeIn": "", "TotalTime": "", "PIC": "", "AllLandings": ""})
		mapped, _, errs := mapImportRow(row, mappings, nil, nil)
		require.Empty(t, errs)
		require.Nil(t, mapped.HobbsStartTenths)
		require.Nil(t, mapped.HobbsEndTenths)
	})
}

func TestForeFlightHobbsColumnsMappedExplicitly(t *testing.T) {
	_, _, suggested := detectImportFormat(foreFlightExportColumns)
	mappings := toMappingLookup(suggested)
	mappings["HobbsStart"] = generated.ImportColumnMapping{SourceColumn: "HobbsStart", TargetField: "hobbsStart"}
	mappings["HobbsEnd"] = generated.ImportColumnMapping{SourceColumn: "HobbsEnd", TargetField: "hobbsEnd"}

	f, errs := importForeFlightRow(t, foreFlightRow(map[string]string{"HobbsStart": "1523.4", "HobbsEnd": "1525.0"}), mappings)
	require.Empty(t, errs)
	require.Equal(t, models.FlightTimeHobbs, f.FlightTimeMethod)
	require.Equal(t, 96, f.TotalTime)
	require.Equal(t, 15234, *f.HobbsStartTenths)
	require.Equal(t, 15250, *f.HobbsEndTenths)
}

func TestNinerlogStandardCSVRoundTripsFlightTimeSources(t *testing.T) {
	dep, arr := "EDDF", "EDDF"
	off, on := "08:00:00", "09:30:00"
	start, end := 15234, 15247
	entered := 83
	date := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	flights := []*models.Flight{
		{Date: date, AircraftReg: "D-EABC", AircraftType: "C172", DepartureICAO: &dep, ArrivalICAO: &arr,
			OffBlockTime: &off, OnBlockTime: &on, FlightTimeMethod: models.FlightTimeHobbs,
			HobbsStartTenths: &start, HobbsEndTenths: &end, TotalTime: 78, AllLandings: 1},
		{Date: date, AircraftReg: "D-EABC", AircraftType: "C172", DepartureICAO: &dep, ArrivalICAO: &arr,
			FlightTimeMethod: models.FlightTimeManual, ManualTotalTime: &entered, TotalTime: 83, AllLandings: 1},
		{Date: date, AircraftReg: "D-EABC", AircraftType: "C172", DepartureICAO: &dep, ArrivalICAO: &arr,
			OffBlockTime: &off, OnBlockTime: &on, FlightTimeMethod: models.FlightTimeBlock, TotalTime: 90, AllLandings: 1},
	}
	for _, f := range flights {
		flightcalc.ApplyAutoCalculations(f, "Pilot", nil)
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	writeStandardCSV(w, flights, exportPrefs{DateFormat: "YYYY-MM-DD", DecimalSeparator: "dot"})
	w.Flush()

	columns, rows, _, err := parseCSV(buf.Bytes())
	require.NoError(t, err)
	tpl, _, suggested := detectImportFormat(columns)
	require.Equal(t, "NINERLOG_CSV", tpl.ID)
	mappings := toMappingLookup(suggested)
	require.Len(t, rows, len(flights))

	for i, want := range flights {
		mapped, extras, errs := mapImportRow(rows[i], mappings, tpl.AuxColumns(columns), nil)
		require.Empty(t, errs, "row %d", i)
		got := buildImportedFlight(uuid.New(), mapped, extras)
		flightcalc.ApplyAutoCalculations(&got, "Pilot", nil)
		require.Equal(t, want.FlightTimeMethod, got.FlightTimeMethod, "row %d", i)
		require.Equal(t, want.TotalTime, got.TotalTime, "row %d", i)
		require.Equal(t, want.HobbsStartTenths, got.HobbsStartTenths, "row %d", i)
		require.Equal(t, want.HobbsEndTenths, got.HobbsEndTenths, "row %d", i)
		require.Equal(t, want.ManualTotalTime, got.ManualTotalTime, "row %d", i)
		require.Equal(t, want.PICTime, got.PICTime, "row %d", i)
		require.False(t, got.PICTimeOverride, "row %d", i)
		require.False(t, got.DualTimeOverride, "row %d", i)
	}
}

// import_samples_premerge.json is the import of every sample file at commit
// 580c2bb.
func TestImportSamplesMatchPreFlightTimeSourceImport(t *testing.T) {
	type rowOut struct {
		Total    int      `json:"total"`
		PIC      int      `json:"pic"`
		Dual     int      `json:"dual"`
		Session  bool     `json:"session"`
		ErrField []string `json:"errFields"`
	}
	type fileOut struct {
		Template string   `json:"template"`
		Rows     []rowOut `json:"rows"`
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "import_samples_premerge.json"))
	require.NoError(t, err)
	var golden map[string]fileOut
	require.NoError(t, json.Unmarshal(raw, &golden))
	require.NotEmpty(t, golden)

	for file, want := range golden {
		t.Run(file, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(importSamplesDir, file))
			require.NoError(t, err)
			columns, rows, _, err := parseCSV(data)
			require.NoError(t, err)
			tpl, _, mappings := detectImportFormat(columns)
			require.Equal(t, want.Template, tpl.ID)
			require.Len(t, rows, len(want.Rows))
			for i, row := range rows {
				mapped, extras, errs := mapImportRow(row, toMappingLookup(mappings), tpl.AuxColumns(columns), nil)
				f := buildImportedFlight(uuid.New(), mapped, extras)
				flightcalc.ApplyAutoCalculations(&f, "Pilot", nil)
				got := rowOut{Total: f.TotalTime, PIC: f.PICTime, Dual: f.DualTime, Session: f.IsSimulator, ErrField: []string{}}
				for _, e := range errs {
					got.ErrField = append(got.ErrField, e.field)
				}
				sort.Strings(got.ErrField)
				if !reflect.DeepEqual(got, want.Rows[i]) {
					t.Errorf("row %d = %+v, was %+v", i+1, got, want.Rows[i])
				}
				require.Equal(t, models.FlightTimeBlock, f.FlightTimeMethod, "row %d", i+1)
				require.False(t, f.PICTimeOverride || f.DualTimeOverride, "row %d", i+1)
			}
		})
	}
}
