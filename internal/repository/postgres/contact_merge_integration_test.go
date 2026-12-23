//go:build integration

package postgres_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/internal/repository/postgres"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/fjaeckel/ninerlog-api/internal/testutil"
	"github.com/google/uuid"
)

func TestContactMergeIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test")
	}
	db := testutil.SetupTestDB(t)
	defer testutil.TeardownTestDB(t, db)

	ctx := context.Background()
	userRepo := postgres.NewUserRepository(db)
	flightRepo := postgres.NewFlightRepository(db)
	crewRepo := postgres.NewFlightCrewRepository(db)
	logbookRepo := postgres.NewLogbookRepository(db)
	contactRepo := postgres.NewContactRepository(db)
	reportsRepo := postgres.NewReportsRepository(db)
	svc := service.NewContactService(contactRepo)

	str := func(s string) *string { return &s }
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -3)
	old := time.Now().Add(-time.Hour)

	type fixture struct {
		userID         uuid.UUID
		target, source *models.Contact
		second         *models.Contact
		flights        map[string]*models.Flight
		signature      uuid.UUID
	}

	setup := func(t *testing.T) *fixture {
		t.Helper()
		fx := &fixture{userID: newReviewUser(t, ctx, userRepo, logbookRepo, true)}
		fx.target = &models.Contact{UserID: fx.userID, Name: "Hans Meier", Email: str("hans@example.com"), Phone: str("  ")}
		fx.source = &models.Contact{UserID: fx.userID, Name: "Meier", Email: str("other@example.com"), Notes: str("CFI")}
		fx.second = &models.Contact{UserID: fx.userID, Name: "H. Meier", Phone: str("+49 170 1"), Notes: str("later")}
		for _, c := range []*models.Contact{fx.target, fx.source, fx.second} {
			if err := contactRepo.Create(ctx, c); err != nil {
				t.Fatalf("create contact: %v", err)
			}
		}
		crew := func(name string, role models.CrewRole, c *models.Contact) models.FlightCrewMember {
			m := models.FlightCrewMember{Name: name, Role: role}
			if c != nil {
				m.ContactID = &c.ID
			}
			return m
		}
		fx.flights = map[string]*models.Flight{}
		add := func(key string, instructor *string, members ...models.FlightCrewMember) {
			f := reviewFlight(fx.userID, day, time.Time{})
			f.InstructorName = instructor
			if key == "linked" || key == "signed" {
				f.PICName = str("Meier")
			}
			if err := flightRepo.CreateWithCrew(ctx, f, members); err != nil {
				t.Fatalf("create %s: %v", key, err)
			}
			fx.flights[key] = f
		}
		add("linked", nil, crew("Meier", models.CrewRoleInstructor, fx.source), crew("Eva Roth", models.CrewRolePassenger, nil))
		add("unlinked", nil, crew(" MEIER ", models.CrewRolePIC, nil))
		add("both", nil,
			crew("Hans Meier", models.CrewRolePIC, fx.target),
			crew("H. Meier", models.CrewRolePIC, fx.second),
			crew("H. Meier", models.CrewRoleExaminer, fx.second))
		add("instructor", str(" meier"))
		add("signed", str("Meier"), crew("Meier", models.CrewRoleInstructor, fx.source))
		add("other", str("Eva Roth"), crew("Eva Roth", models.CrewRolePIC, nil))

		if err := db.QueryRowContext(ctx,
			`INSERT INTO flight_signatures (flight_id, user_id, method, status, contact_id)
			 VALUES ($1, $2, 'live', 'completed', $3) RETURNING id`,
			fx.flights["signed"].ID, fx.userID, fx.source.ID).Scan(&fx.signature); err != nil {
			t.Fatalf("create signature: %v", err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE flights SET signature_id = $1 WHERE id = $2`, fx.signature, fx.flights["signed"].ID); err != nil {
			t.Fatalf("lock flight: %v", err)
		}
		return fx
	}

	merge := func(t *testing.T, fx *fixture, opts models.ContactMergeOptions) *models.ContactMergeResult {
		t.Helper()
		res, err := svc.MergeContacts(ctx, fx.userID, fx.target.ID, []uuid.UUID{fx.source.ID, fx.second.ID}, opts)
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		return res
	}
	crewOf := func(t *testing.T, fx *fixture, key string) []models.FlightCrewMember {
		t.Helper()
		members, err := crewRepo.GetByFlightID(ctx, fx.flights[key].ID)
		if err != nil {
			t.Fatalf("crew of %s: %v", key, err)
		}
		return members
	}
	picOf := func(t *testing.T, fx *fixture, key string) string {
		t.Helper()
		var name sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT pic_name FROM flights WHERE id = $1`, fx.flights[key].ID).Scan(&name); err != nil {
			t.Fatalf("PIC of %s: %v", key, err)
		}
		return name.String
	}
	instructorOf := func(t *testing.T, fx *fixture, key string) string {
		t.Helper()
		var name sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT instructor_name FROM flights WHERE id = $1`, fx.flights[key].ID).Scan(&name); err != nil {
			t.Fatalf("instructor of %s: %v", key, err)
		}
		return name.String
	}

	t.Run("folds crew, fields and analytics into the target", func(t *testing.T) {
		fx := setup(t)
		res := merge(t, fx, models.ContactMergeOptions{})

		if res.ContactsMerged != 2 || res.CrewEntriesUpdated != 4 || res.FlightsUpdated != 3 ||
			res.SignedFlightsSkipped != 1 || res.PICNamesUpdated != 1 || res.InstructorNamesUpdated != 0 || res.DryRun {
			t.Errorf("result = %+v", res)
		}

		contacts, err := contactRepo.GetByUserID(ctx, fx.userID, nil)
		if err != nil || len(contacts) != 1 {
			t.Fatalf("contacts = %d, err = %v, want 1", len(contacts), err)
		}
		c := contacts[0]
		if c.ID != fx.target.ID || c.Name != "Hans Meier" || *c.Email != "hans@example.com" || *c.Phone != "+49 170 1" || *c.Notes != "CFI" {
			t.Errorf("merged contact = %+v", c)
		}

		for key, want := range map[string]int{"linked": 1, "unlinked": 1, "both": 2} {
			got := 0
			for _, m := range crewOf(t, fx, key) {
				if m.Name == "Eva Roth" {
					if m.ContactID != nil {
						t.Error("an unrelated crew entry was linked")
					}
					continue
				}
				got++
				if m.Name != "Hans Meier" || m.ContactID == nil || *m.ContactID != fx.target.ID {
					t.Errorf("%s: crew = %+v", key, m)
				}
			}
			if got != want {
				t.Errorf("%s: merged crew entries = %d, want %d", key, got, want)
			}
		}

		rows, err := reportsRepo.ByCrew(ctx, fx.userID, 0, 0)
		if err != nil {
			t.Fatalf("ByCrew: %v", err)
		}
		if len(rows) != 2 {
			t.Errorf("crew analytics rows = %d, want the merged person and Eva Roth: %+v", len(rows), rows)
		}
		if got := picOf(t, fx, "linked"); got != "Hans Meier" {
			t.Errorf("PIC name = %q", got)
		}
		if got := instructorOf(t, fx, "instructor"); got != " meier" {
			t.Errorf("instructor name = %q, want it unchanged without the option", got)
		}
	})

	t.Run("signed flights keep their names and gain no revision", func(t *testing.T) {
		fx := setup(t)
		res := merge(t, fx, models.ContactMergeOptions{RewriteInstructorNames: true})
		if res.SignedFlightsSkipped != 1 {
			t.Errorf("signed flights skipped = %d, want 1", res.SignedFlightsSkipped)
		}

		members := crewOf(t, fx, "signed")
		if len(members) != 1 || members[0].Name != "Meier" || members[0].ContactID == nil || *members[0].ContactID != fx.target.ID {
			t.Errorf("signed crew = %+v, want the signed name linked to the target", members)
		}
		if got := instructorOf(t, fx, "signed"); got != "Meier" {
			t.Errorf("signed instructor name = %q", got)
		}
		if got := picOf(t, fx, "signed"); got != "Meier" {
			t.Errorf("signed PIC name = %q", got)
		}
		rows, err := reportsRepo.ByInstructor(ctx, fx.userID, 0, 0)
		if err != nil {
			t.Fatalf("ByInstructor: %v", err)
		}
		flights := map[string]int{}
		for _, r := range rows {
			flights[r.Name] = r.Flights
		}
		// linked, both, instructor and signed; Eva Roth on other.
		if len(rows) != 2 || flights["Eva Roth"] != 1 || flights["Hans Meier"] != 4 {
			t.Errorf("instructor analytics = %v, want one row under the target's name", flights)
		}
		if revs, err := logbookRepo.ListRevisions(ctx, fx.userID, fx.flights["signed"].ID); err != nil || len(revs) != 0 {
			t.Errorf("signed revisions = %d, err = %v, want 0", len(revs), err)
		}

		// The signed flight, still under "Meier", is made the newest.
		if _, err := db.ExecContext(ctx, `UPDATE flights SET date = date + 1 WHERE id = $1`, fx.flights["signed"].ID); err != nil {
			t.Fatalf("move flight: %v", err)
		}
		for name, report := range map[string]func(context.Context, uuid.UUID, int, int) ([]*repository.AnalyticsPersonRow, error){
			"instructor": reportsRepo.ByInstructor, "crew": reportsRepo.ByCrew,
		} {
			rows, err := report(ctx, fx.userID, 0, 0)
			if err != nil {
				t.Fatalf("%s analytics: %v", name, err)
			}
			for _, r := range rows {
				if r.Name != "Hans Meier" && r.Name != "Eva Roth" {
					t.Errorf("%s analytics list %q, want the target's name", name, r.Name)
				}
			}
		}
		var sigContact uuid.UUID
		if err := db.QueryRowContext(ctx, `SELECT contact_id FROM flight_signatures WHERE id = $1`, fx.signature).Scan(&sigContact); err != nil || sigContact != fx.target.ID {
			t.Errorf("signature contact = %v, err = %v", sigContact, err)
		}
	})

	t.Run("rewrites instructor names on request", func(t *testing.T) {
		fx := setup(t)
		res := merge(t, fx, models.ContactMergeOptions{RewriteInstructorNames: true})
		if res.InstructorNamesUpdated != 1 || res.FlightsUpdated != 4 {
			t.Errorf("result = %+v, want 1 instructor name on 4 flights", res)
		}
		if got := instructorOf(t, fx, "instructor"); got != "Hans Meier" {
			t.Errorf("instructor name = %q", got)
		}
		if got := instructorOf(t, fx, "other"); got != "Eva Roth" {
			t.Errorf("unrelated instructor name = %q", got)
		}
	})

	t.Run("records one system revision per changed flight", func(t *testing.T) {
		fx := setup(t)
		merge(t, fx, models.ContactMergeOptions{RewriteInstructorNames: true})
		for _, key := range []string{"linked", "unlinked", "both", "instructor"} {
			revs, err := logbookRepo.ListRevisions(ctx, fx.userID, fx.flights[key].ID)
			if err != nil || len(revs) != 1 {
				t.Fatalf("%s: revisions = %d, err = %v, want 1", key, len(revs), err)
			}
			r := revs[0]
			if r.Source != repository.ChangeSourceContactRename || r.IsCorrection || r.Reason == nil ||
				*r.Reason != "Crew contact merged: Meier, H. Meier → Hans Meier" {
				t.Errorf("%s: revision = %+v", key, r)
			}
		}
	})

	t.Run("reaches delta sync", func(t *testing.T) {
		fx := setup(t)
		if _, err := db.ExecContext(ctx, `ALTER TABLE flights DISABLE TRIGGER update_flights_updated_at`); err != nil {
			t.Fatal(err)
		}
		_, err := db.ExecContext(ctx, `UPDATE flights SET updated_at = $1 WHERE user_id = $2`, old, fx.userID)
		if _, enableErr := db.ExecContext(ctx, `ALTER TABLE flights ENABLE TRIGGER update_flights_updated_at`); err != nil || enableErr != nil {
			t.Fatal(err, enableErr)
		}
		merge(t, fx, models.ContactMergeOptions{})
		for key, want := range map[string]bool{"linked": true, "both": true, "signed": true, "other": false, "instructor": false} {
			var bumped bool
			if err := db.QueryRowContext(ctx, `SELECT updated_at > $1 FROM flights WHERE id = $2`, old.Add(time.Minute), fx.flights[key].ID).Scan(&bumped); err != nil || bumped != want {
				t.Errorf("%s: updated = %v, err = %v, want %v", key, bumped, err, want)
			}
		}
		var tombstones int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM deletion_tombstones WHERE user_id = $1 AND entity_type = 'contact' AND entity_id IN ($2, $3)`,
			fx.userID, fx.source.ID, fx.second.ID).Scan(&tombstones); err != nil || tombstones != 2 {
			t.Errorf("tombstones = %d, err = %v, want 2", tombstones, err)
		}
	})

	t.Run("dry run reports the same result and stores nothing", func(t *testing.T) {
		fx := setup(t)
		preview := merge(t, fx, models.ContactMergeOptions{RewriteInstructorNames: true, DryRun: true})
		if !preview.DryRun {
			t.Error("the preview is not marked as one")
		}
		contacts, err := contactRepo.GetByUserID(ctx, fx.userID, nil)
		if err != nil || len(contacts) != 3 {
			t.Fatalf("contacts after the preview = %d, err = %v, want 3", len(contacts), err)
		}
		if m := crewOf(t, fx, "linked"); len(m) != 2 || (m[0].Name != "Meier" && m[1].Name != "Meier") {
			t.Errorf("crew after the preview = %+v", m)
		}

		done := merge(t, fx, models.ContactMergeOptions{RewriteInstructorNames: true})
		preview.Contact, done.Contact, preview.DryRun = nil, nil, false
		if *preview != *done {
			t.Errorf("preview = %+v, merge = %+v", preview, done)
		}
	})

	t.Run("an unlinked entry already under the target's name is not repeated", func(t *testing.T) {
		fx := setup(t)
		if _, err := db.ExecContext(ctx, `UPDATE flight_crew_members SET contact_id = NULL WHERE flight_id = $1 AND name = 'Hans Meier'`, fx.flights["both"].ID); err != nil {
			t.Fatal(err)
		}
		merge(t, fx, models.ContactMergeOptions{})
		members := crewOf(t, fx, "both")
		if len(members) != 2 {
			t.Fatalf("crew = %+v, want one PIC and one Examiner entry", members)
		}
		for _, m := range members {
			if m.ContactID == nil || *m.ContactID != fx.target.ID {
				t.Errorf("crew = %+v, want it linked to the target", m)
			}
		}
	})

	t.Run("waits for a flight save that links the source", func(t *testing.T) {
		fx := setup(t)
		save, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer save.Rollback() //nolint:errcheck // no-op after Commit
		if _, err := save.ExecContext(ctx, `UPDATE flights SET remarks = 'x' WHERE id = $1`, fx.flights["linked"].ID); err != nil {
			t.Fatal(err)
		}

		type outcome struct {
			res *models.ContactMergeResult
			err error
		}
		done := make(chan outcome, 1)
		go func() {
			res, err := svc.MergeContacts(ctx, fx.userID, fx.target.ID, []uuid.UUID{fx.source.ID}, models.ContactMergeOptions{})
			done <- outcome{res, err}
		}()
		time.Sleep(300 * time.Millisecond)

		if _, err := save.ExecContext(ctx,
			`INSERT INTO flight_crew_members (flight_id, contact_id, name, role) VALUES ($1, $2, 'Meier', 'SIC')`,
			fx.flights["linked"].ID, fx.source.ID); err != nil {
			t.Fatalf("the save failed: %v", err)
		}
		if err := save.Commit(); err != nil {
			t.Fatal(err)
		}
		out := <-done
		if out.err != nil {
			t.Fatalf("merge: %v", out.err)
		}
		if out.res.CrewEntriesUpdated != 3 {
			t.Errorf("crew entries = %d, want 3 with the one just saved", out.res.CrewEntriesUpdated)
		}
	})

	t.Run("a rename and a merge of one contact do not deadlock", func(t *testing.T) {
		for range 15 {
			fx := setup(t)
			start, done := make(chan struct{}), make(chan error, 2)
			go func() {
				<-start
				_, err := svc.UpdateContact(ctx, &models.Contact{ID: fx.source.ID, Name: "Maier"}, fx.userID)
				done <- err
			}()
			go func() {
				<-start
				_, err := svc.MergeContacts(ctx, fx.userID, fx.target.ID, []uuid.UUID{fx.source.ID}, models.ContactMergeOptions{})
				done <- err
			}()
			close(start)
			for range 2 {
				if err := <-done; err != nil && !errors.Is(err, service.ErrContactNotFound) {
					t.Fatalf("error = %v", err)
				}
			}
		}
	})

	t.Run("lists the contacts that shared a flight", func(t *testing.T) {
		fx := setup(t)
		// The unlinked spelling on this flight stands for the first source.
		if err := flightRepo.CreateWithCrew(ctx, reviewFlight(fx.userID, day, time.Time{}), []models.FlightCrewMember{
			{Name: "meier", Role: models.CrewRolePIC}, {Name: "H. Meier", Role: models.CrewRoleSIC, ContactID: &fx.second.ID},
		}); err != nil {
			t.Fatal(err)
		}
		pairs, err := contactRepo.SharedFlightPairs(ctx, fx.userID)
		if err != nil {
			t.Fatal(err)
		}
		if len(pairs) != 2 || !pairs[repository.NewContactPair(fx.second.ID, fx.target.ID)] ||
			!pairs[repository.NewContactPair(fx.source.ID, fx.second.ID)] {
			t.Errorf("pairs = %v, want the second source with the target and with the first source", pairs)
		}
	})

	t.Run("rejects a contact the user does not own and stores nothing", func(t *testing.T) {
		fx, stranger := setup(t), setup(t)
		for _, sources := range [][]uuid.UUID{{fx.source.ID, stranger.source.ID}, {fx.source.ID, uuid.New()}} {
			if _, err := contactRepo.Merge(ctx, fx.userID, fx.target.ID, sources, models.ContactMergeOptions{}, "x"); !errors.Is(err, repository.ErrNotFound) {
				t.Errorf("error = %v, want ErrNotFound", err)
			}
		}
		if contacts, err := contactRepo.GetByUserID(ctx, fx.userID, nil); err != nil || len(contacts) != 3 {
			t.Errorf("contacts = %d, err = %v, want 3", len(contacts), err)
		}
	})
}
