//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/internal/repository/postgres"
	"github.com/fjaeckel/ninerlog-api/internal/testutil"
	"github.com/google/uuid"
)

func TestReportsPeopleIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test")
	}

	db := testutil.SetupTestDB(t)
	defer testutil.TeardownTestDB(t, db)

	ctx := context.Background()
	userRepo := postgres.NewUserRepository(db)
	flightRepo := postgres.NewFlightRepository(db)
	contactRepo := postgres.NewContactRepository(db)
	reportsRepo := postgres.NewReportsRepository(db)

	user := testutil.CreateTestUser("people-reports@example.com", "Amelia Earhart", "hash")
	if err := userRepo.Create(ctx, user); err != nil {
		t.Fatalf("create user: %v", err)
	}

	keller := &models.Contact{UserID: user.ID, Name: "Max Keller"}
	if err := contactRepo.Create(ctx, keller); err != nil {
		t.Fatalf("create contact: %v", err)
	}

	day := func(d int) time.Time { return time.Date(2024, time.March, d, 0, 0, 0, 0, time.UTC) }
	name := func(s string) *string { return &s }
	crew := func(n string, role models.CrewRole, contactID *uuid.UUID) models.FlightCrewMember {
		return models.FlightCrewMember{Name: n, Role: role, ContactID: contactID}
	}
	dual := func(d, minutes int, instructor *string) *models.Flight {
		return &models.Flight{
			UserID: user.ID, Date: day(d), AircraftReg: "D-EABC", AircraftType: "C172",
			TotalTime: minutes, DualTime: minutes, LandingsDay: 1, AllLandings: 1,
			InstructorName: instructor,
		}
	}
	create := func(f *models.Flight, members ...models.FlightCrewMember) {
		t.Helper()
		if err := flightRepo.CreateWithCrew(ctx, f, members); err != nil {
			t.Fatalf("create flight: %v", err)
		}
	}

	// Imported style: instructor only as a crew member, owner listed as Student.
	create(dual(1, 60, nil),
		crew("Hanna Vogt", models.CrewRoleInstructor, nil),
		crew("Earhart, Amelia", models.CrewRoleStudent, nil))
	// Same instructor named both ways.
	create(dual(2, 45, name("Hanna Vogt")),
		crew(" HANNA VOGT ", models.CrewRoleInstructor, nil))
	// instructor_name only.
	create(dual(3, 30, name("Hanna Vogt")))
	// Examiner as crew; owner listed under their own name.
	create(dual(4, 90, nil),
		crew("Peter Lang", models.CrewRoleExaminer, nil),
		crew("  amelia earhart ", models.CrewRoleStudent, nil))
	// Contact-linked crew entry plus a differently cased instructor_name.
	create(dual(5, 50, name("max keller")),
		crew("Max Keller", models.CrewRoleInstructor, &keller.ID))
	// Owner listed as Instructor is never their own instructor.
	create(dual(6, 20, nil),
		crew("Amelia Earhart", models.CrewRoleInstructor, nil),
		crew("Fred Noonan", models.CrewRoleSIC, nil))

	byName := func(rows []*repository.AnalyticsPersonRow) map[string]*repository.AnalyticsPersonRow {
		out := map[string]*repository.AnalyticsPersonRow{}
		for _, r := range rows {
			out[r.Name] = r
		}
		return out
	}

	t.Run("instructors cover instructor_name and Instructor/Examiner crew once per flight", func(t *testing.T) {
		rows, err := reportsRepo.ByInstructor(ctx, user.ID, 0, 0)
		if err != nil {
			t.Fatalf("ByInstructor: %v", err)
		}
		if len(rows) != 3 {
			t.Fatalf("got %d instructors, want 3: %+v", len(rows), rows)
		}
		got := byName(rows)

		vogt := got["Hanna Vogt"]
		if vogt == nil {
			t.Fatalf("Hanna Vogt missing: %+v", rows)
		}
		if vogt.Flights != 3 || vogt.TotalMinutes != 135 {
			t.Errorf("Hanna Vogt = %d flights / %d min, want 3 / 135", vogt.Flights, vogt.TotalMinutes)
		}
		if vogt.LastFlightDate == nil || !vogt.LastFlightDate.Equal(day(3)) {
			t.Errorf("Hanna Vogt last flight = %v, want %v", vogt.LastFlightDate, day(3))
		}

		if lang := got["Peter Lang"]; lang == nil || lang.Flights != 1 || lang.TotalMinutes != 90 {
			t.Errorf("Peter Lang = %+v, want 1 flight / 90 min", lang)
		}

		var kellerRow *repository.AnalyticsPersonRow
		for _, r := range rows {
			if r.Name == "Max Keller" || r.Name == "max keller" {
				kellerRow = r
			}
		}
		if kellerRow == nil || kellerRow.Flights != 1 || kellerRow.TotalMinutes != 50 {
			t.Errorf("Max Keller = %+v, want 1 flight / 50 min", kellerRow)
		}

		for _, r := range rows {
			if r.Name == "Amelia Earhart" || r.Name == "Amelia Earhart" {
				t.Errorf("owner listed as instructor: %+v", r)
			}
		}

		if rows[0].Name != "Hanna Vogt" || rows[1].Name != "Peter Lang" {
			t.Errorf("order = %s, %s, want Hanna Vogt, Peter Lang first", rows[0].Name, rows[1].Name)
		}
	})

	t.Run("crew excludes the owner in any spelling", func(t *testing.T) {
		rows, err := reportsRepo.ByCrew(ctx, user.ID, 0, 0)
		if err != nil {
			t.Fatalf("ByCrew: %v", err)
		}
		got := byName(rows)
		for _, n := range []string{"Earhart, Amelia", "amelia earhart", "Amelia Earhart"} {
			if got[n] != nil {
				t.Errorf("owner listed under Crew as %q: %+v", n, got[n])
			}
		}
		for _, n := range []string{"HANNA VOGT", "Peter Lang", "Max Keller", "Fred Noonan"} {
			if got[n] == nil {
				t.Errorf("%s missing from Crew: %+v", n, rows)
			}
		}
		if len(rows) != 4 {
			t.Errorf("got %d crew rows, want 4: %+v", len(rows), rows)
		}
		if v := got["HANNA VOGT"]; v != nil && v.Flights != 2 {
			t.Errorf("HANNA VOGT crew flights = %d, want 2", v.Flights)
		}
	})

	t.Run("limit applies after folding", func(t *testing.T) {
		rows, err := reportsRepo.ByInstructor(ctx, user.ID, 0, 1)
		if err != nil {
			t.Fatalf("ByInstructor: %v", err)
		}
		if len(rows) != 1 || rows[0].Name != "Hanna Vogt" {
			t.Errorf("top instructor = %+v, want Hanna Vogt", rows)
		}
	})
}
