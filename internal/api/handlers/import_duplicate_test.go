package handlers

import (
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// findDuplicateLinear is the reference linear scan over every existing flight.
func findDuplicateLinear(flight generated.FlightCreate, existing []*models.Flight) *openapi_types.UUID {
	sim := isSimulatorCreate(&flight)
	date := flight.Date.String()
	within := func(a, b int) bool { return max(a-b, b-a) <= duplicateToleranceMinutes }
	sameAirport := func(stored *string, imported string) bool {
		if stored == nil {
			return imported == ""
		}
		return strings.EqualFold(*stored, imported)
	}
	for _, e := range existing {
		if e.Date.Format("2006-01-02") != date || e.IsSimulator != sim {
			continue
		}
		var match bool
		if sim {
			match = strings.EqualFold(safeStr(e.FSTDType), safeStr(flight.FstdType)) &&
				within(e.SimulatedFlightTime, getIntOrDefault(flight.SimulatedFlightTime, 0))
		} else {
			match = strings.EqualFold(e.AircraftReg, safeStr(flight.AircraftReg)) &&
				sameAirport(e.DepartureICAO, safeStr(flight.DepartureIcao)) &&
				sameAirport(e.ArrivalICAO, safeStr(flight.ArrivalIcao)) &&
				within(e.TotalTime, importedTotalTime(flight))
		}
		if match {
			id := openapi_types.UUID(e.ID)
			return &id
		}
	}
	return nil
}

var dupTestBase = time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)

func pick[T any](r *rand.Rand, xs ...T) T { return xs[r.Intn(len(xs))] }

func optStr(r *rand.Rand, xs ...string) *string {
	if r.Intn(4) == 0 {
		return nil
	}
	s := pick(r, xs...)
	return &s
}

func randomExistingFlight(r *rand.Rand, days int) *models.Flight {
	loc := pick(r, time.UTC, time.FixedZone("UTC+2", 2*3600), time.FixedZone("UTC-5", -5*3600))
	d := dupTestBase.AddDate(0, 0, r.Intn(days))
	f := &models.Flight{
		ID:   uuid.New(),
		Date: time.Date(d.Year(), d.Month(), d.Day(), pick(r, 0, 0, 12, 23), 0, 0, 0, loc),
	}
	if r.Intn(10) < 3 {
		f.IsSimulator = true
		f.FSTDType = optStr(r, "FFS A320", "ffs a320", "FNPT II", "")
		f.SimulatedFlightTime = 60 + r.Intn(17) - 8
		return f
	}
	f.AircraftReg = pick(r, "D-EABC", "d-eabc", "D-EXYZ", "")
	f.DepartureICAO = optStr(r, "EDDF", "eddf", "EDDH", "")
	f.ArrivalICAO = optStr(r, "EDDH", "eddh", "EDDF", "")
	f.TotalTime = 60 + r.Intn(17) - 8
	return f
}

func randomImportedFlight(r *rand.Rand, days int) generated.FlightCreate {
	f := generated.FlightCreate{Date: openapi_types.Date{Time: dupTestBase.AddDate(0, 0, r.Intn(days))}}
	if r.Intn(10) < 3 {
		sim := true
		f.IsSimulator = &sim
		f.FstdType = optStr(r, "FFS A320", "FFS a320", "FNPT II", "")
		if r.Intn(5) > 0 {
			v := 60 + r.Intn(17) - 8
			f.SimulatedFlightTime = &v
		}
		return f
	}
	if r.Intn(8) == 0 {
		notSim := false
		f.IsSimulator = &notSim
	}
	f.AircraftReg = optStr(r, "D-EABC", "D-EaBc", "D-EXYZ", "")
	f.DepartureIcao = optStr(r, "EDDF", "Eddf", "EDDH", "")
	f.ArrivalIcao = optStr(r, "EDDH", "eDDH", "EDDF", "")
	switch r.Intn(3) {
	case 0:
		v := 60 + r.Intn(17) - 8
		f.TotalTime = &v
	case 1:
		off, on := "08:00", time.Date(0, 1, 1, 9, r.Intn(17)-8, 0, 0, time.UTC).Format("15:04")
		f.OffBlockTime, f.OnBlockTime = &off, &on
	}
	return f
}

func TestDuplicateIndex_MatchesLinearScan(t *testing.T) {
	for seed := int64(1); seed <= 200; seed++ {
		r := rand.New(rand.NewSource(seed))
		days := 1 + r.Intn(4)
		existing := make([]*models.Flight, r.Intn(60))
		for i := range existing {
			existing[i] = randomExistingFlight(r, days)
		}
		idx := newDuplicateIndex(existing)
		for i := 0; i < 200; i++ {
			flight := randomImportedFlight(r, days+1)
			want := findDuplicateLinear(flight, existing)
			got := idx.find(flight)
			if (want == nil) != (got == nil) || want != nil && *want != *got {
				t.Fatalf("seed %d row %d: got %v, want %v for %+v", seed, i, got, want, flight)
			}
		}
	}
}

func TestDuplicateIndex_FirstMatchInExistingOrder(t *testing.T) {
	dep, arr := "EDDF", "EDDH"
	day := func(hour int) time.Time { return time.Date(2026, 1, 15, hour, 0, 0, 0, time.UTC) }
	existing := []*models.Flight{
		{ID: uuid.New(), Date: day(0), IsSimulator: true, SimulatedFlightTime: 60},
		{ID: uuid.New(), Date: day(8), AircraftReg: "D-EABC", DepartureICAO: &dep, ArrivalICAO: &arr, TotalTime: 66},
		{ID: uuid.New(), Date: day(9), AircraftReg: "d-eabc", DepartureICAO: &dep, ArrivalICAO: &arr, TotalTime: 60},
		{ID: uuid.New(), Date: day(10), AircraftReg: "D-EABC", DepartureICAO: &dep, ArrivalICAO: &arr, TotalTime: 54},
	}
	total, reg := 60, "D-EABC"
	flight := generated.FlightCreate{
		Date: openapi_types.Date{Time: day(0)}, AircraftReg: &reg,
		DepartureIcao: &dep, ArrivalIcao: &arr, TotalTime: &total,
	}
	got := newDuplicateIndex(existing).find(flight)
	if got == nil || uuid.UUID(*got) != existing[1].ID {
		t.Fatalf("got %v, want first match %v", got, existing[1].ID)
	}
	for _, tc := range []struct {
		total int
		want  *uuid.UUID
	}{
		{72, &existing[1].ID}, {73, nil}, {48, &existing[3].ID}, {47, nil},
	} {
		total = tc.total
		got := newDuplicateIndex(existing).find(flight)
		if (got == nil) != (tc.want == nil) || got != nil && uuid.UUID(*got) != *tc.want {
			t.Errorf("total %d: got %v, want %v", tc.total, got, tc.want)
		}
	}
}

func dupBenchData(n int) ([]*models.Flight, []generated.FlightCreate) {
	r := rand.New(rand.NewSource(42))
	const days = 3650
	existing := make([]*models.Flight, n)
	for i := range existing {
		existing[i] = randomExistingFlight(r, days)
	}
	rows := make([]generated.FlightCreate, n)
	for i := range rows {
		rows[i] = randomImportedFlight(r, days)
	}
	return existing, rows
}

func BenchmarkFindDuplicate_10kRows10kFlights(b *testing.B) {
	existing, rows := dupBenchData(10000)
	b.ResetTimer()
	for b.Loop() {
		idx := newDuplicateIndex(existing)
		for _, row := range rows {
			idx.find(row)
		}
	}
}

func BenchmarkFindDuplicateLinear_10kRows10kFlights(b *testing.B) {
	existing, rows := dupBenchData(10000)
	b.ResetTimer()
	for b.Loop() {
		for _, row := range rows {
			findDuplicateLinear(row, existing)
		}
	}
}
