package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/google/uuid"
)

// countingFlightRepo counts the flight repository calls of a recalculation
// and lists copies of the stored flights.
type countingFlightRepo struct {
	*mockFlightRepo
	getByID, getByUserID, update int
	sources                      []string
}

func (r *countingFlightRepo) GetByID(ctx context.Context, id uuid.UUID) (*models.Flight, error) {
	r.getByID++
	return r.mockFlightRepo.GetByID(ctx, id)
}

func (r *countingFlightRepo) GetByUserID(ctx context.Context, userID uuid.UUID, opts *repository.FlightQueryOptions) ([]*models.Flight, error) {
	r.getByUserID++
	stored, err := r.mockFlightRepo.GetByUserID(ctx, userID, opts)
	if err != nil {
		return nil, err
	}
	out := make([]*models.Flight, len(stored))
	for i, f := range stored {
		cp := *f
		out[i] = &cp
	}
	return out, nil
}

func (r *countingFlightRepo) Update(ctx context.Context, f *models.Flight) error {
	r.update++
	cc, _ := repository.ChangeContextFrom(ctx)
	r.sources = append(r.sources, cc.Source)
	return r.mockFlightRepo.Update(ctx, f)
}

// countingCrewRepo counts the crew reads of a recalculation.
type countingCrewRepo struct {
	*stubFlightCrewRepo
	single, batch int
	batchIDs      int
}

func (r *countingCrewRepo) GetByFlightID(ctx context.Context, id uuid.UUID) ([]models.FlightCrewMember, error) {
	r.single++
	return r.stubFlightCrewRepo.GetByFlightID(ctx, id)
}

func (r *countingCrewRepo) GetByFlightIDs(_ context.Context, ids []uuid.UUID) (map[uuid.UUID][]models.FlightCrewMember, error) {
	r.batch++
	r.batchIDs += len(ids)
	out := make(map[uuid.UUID][]models.FlightCrewMember, len(ids))
	for _, id := range ids {
		if cm, ok := r.saved[id]; ok {
			out[id] = cm
		}
	}
	return out, nil
}

type recalcEnv struct {
	h       *APIHandler
	userID  uuid.UUID
	flights *countingFlightRepo
	crew    *countingCrewRepo
}

func newRecalcEnv(t *testing.T) *recalcEnv {
	t.Helper()
	h, userRepo := setupTestHandler()
	user := &models.User{Email: uuid.NewString() + "@example.com", Name: "Recalc Pilot"}
	if err := userRepo.Create(context.Background(), user); err != nil {
		t.Fatalf("creating user: %v", err)
	}
	env := &recalcEnv{
		h:       h,
		userID:  user.ID,
		flights: &countingFlightRepo{mockFlightRepo: newMockFlightRepo()},
		crew:    &countingCrewRepo{stubFlightCrewRepo: &stubFlightCrewRepo{saved: map[uuid.UUID][]models.FlightCrewMember{}}},
	}
	h.flightService = service.NewFlightService(env.flights, nil)
	h.flightCrewRepo = env.crew
	return env
}

// addFlight stores a solo-eligible PIC flight for owner.
func (e *recalcEnv) addFlight(owner uuid.UUID, day int) *models.Flight {
	f := &models.Flight{
		ID:           uuid.New(),
		UserID:       owner,
		Date:         time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, day),
		AircraftReg:  "D-EABC",
		AircraftType: "C172",
		TotalTime:    90,
		IsPIC:        true,
		PICTime:      90,
		LandingsDay:  1,
		CreatedAt:    time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	e.flights.flights[f.ID] = f
	return f
}

func (e *recalcEnv) resetCounts() {
	e.flights.getByID, e.flights.getByUserID, e.flights.update = 0, 0, 0
	e.flights.sources = nil
	e.crew.single, e.crew.batch, e.crew.batchIDs = 0, 0, 0
}

type recalcResult struct {
	Updated int `json:"updated"`
	Errors  int `json:"errors"`
	Total   int `json:"total"`
}

func (e *recalcEnv) run(t *testing.T) recalcResult {
	t.Helper()
	w := httptest.NewRecorder()
	c := authenticatedContext(w, e.userID)
	c.Request = httptest.NewRequest("POST", "/flights/recalculate", nil)
	e.h.RecalculateFlights(c)
	if w.Code != http.StatusOK {
		t.Fatalf("RecalculateFlights() status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var res recalcResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	return res
}

func TestRecalculateFlights_RepositoryCallsAreConstantPerFlight(t *testing.T) {
	for _, n := range []int{1, 10, 100} {
		env := newRecalcEnv(t)
		for i := 0; i < n; i++ {
			env.addFlight(env.userID, i)
		}
		env.resetCounts()

		res := env.run(t)

		if res != (recalcResult{Updated: n, Errors: 0, Total: n}) {
			t.Errorf("n=%d: result = %+v, want updated=%d errors=0 total=%d", n, res, n, n)
		}
		if env.flights.getByUserID != 1 {
			t.Errorf("n=%d: GetByUserID calls = %d, want 1", n, env.flights.getByUserID)
		}
		if env.flights.getByID != n {
			t.Errorf("n=%d: GetByID calls = %d, want %d", n, env.flights.getByID, n)
		}
		if env.flights.update != n {
			t.Errorf("n=%d: Update calls = %d, want %d", n, env.flights.update, n)
		}
		if env.crew.single != 0 {
			t.Errorf("n=%d: GetByFlightID calls = %d, want 0", n, env.crew.single)
		}
		if env.crew.batch != 1 || env.crew.batchIDs != n {
			t.Errorf("n=%d: GetByFlightIDs calls = %d with %d IDs, want 1 with %d", n, env.crew.batch, env.crew.batchIDs, n)
		}
		for _, src := range env.flights.sources {
			if src != repository.ChangeSourceRecalc {
				t.Errorf("n=%d: change source = %q, want %q", n, src, repository.ChangeSourceRecalc)
			}
		}
	}
}

func TestRecalculateFlights_UsesBatchLoadedCrew(t *testing.T) {
	env := newRecalcEnv(t)
	withCrew := env.addFlight(env.userID, 0)
	solo := env.addFlight(env.userID, 1)
	env.crew.saved[withCrew.ID] = []models.FlightCrewMember{
		{FlightID: withCrew.ID, Name: "Jane Passenger", Role: models.CrewRolePassenger},
	}

	res := env.run(t)

	if res != (recalcResult{Updated: 2, Errors: 0, Total: 2}) {
		t.Fatalf("result = %+v, want updated=2 errors=0 total=2", res)
	}
	if got := env.flights.flights[withCrew.ID].SoloTime; got != 0 {
		t.Errorf("SoloTime with passenger = %d, want 0", got)
	}
	if got := env.flights.flights[solo.ID].SoloTime; got != 90 {
		t.Errorf("SoloTime without crew = %d, want 90", got)
	}
}

func TestRecalculateFlights_LockedFlightCountsAsError(t *testing.T) {
	env := newRecalcEnv(t)
	env.addFlight(env.userID, 0)
	locked := env.addFlight(env.userID, 1)
	sigID := uuid.New()
	locked.SignatureID = &sigID
	lockedBefore := *locked
	env.resetCounts()

	res := env.run(t)

	if res != (recalcResult{Updated: 1, Errors: 1, Total: 2}) {
		t.Errorf("result = %+v, want updated=1 errors=1 total=2", res)
	}
	if env.flights.update != 1 {
		t.Errorf("Update calls = %d, want 1", env.flights.update)
	}
	if got := env.flights.flights[locked.ID]; got.SoloTime != lockedBefore.SoloTime || got.SignatureID == nil {
		t.Errorf("locked flight was rewritten: %+v", got)
	}
}

func TestRecalculateFlights_OnlyTouchesOwnFlights(t *testing.T) {
	env := newRecalcEnv(t)
	env.addFlight(env.userID, 0)
	other := env.addFlight(uuid.New(), 1)
	env.resetCounts()

	res := env.run(t)

	if res != (recalcResult{Updated: 1, Errors: 0, Total: 1}) {
		t.Errorf("result = %+v, want updated=1 errors=0 total=1", res)
	}
	if got := env.flights.flights[other.ID].SoloTime; got != 0 {
		t.Errorf("other user's flight SoloTime = %d, want 0", got)
	}
}
