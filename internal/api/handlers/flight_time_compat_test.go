package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/fjaeckel/ninerlog-api/internal/service/flightcalc"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type flightTimeEnv struct {
	h      *APIHandler
	userID uuid.UUID
	repo   *mockFlightRepo
}

func newFlightTimeEnv(t *testing.T) *flightTimeEnv {
	t.Helper()
	h, userRepo := setupTestHandler()
	repo := newMockFlightRepo()
	h.flightService = service.NewFlightService(repo, nil)
	userID := uuid.New()
	userRepo.users[userID] = &models.User{ID: userID, Email: "pilot@example.com", Name: "Pilot"}
	return &flightTimeEnv{h: h, userID: userID, repo: repo}
}

func (e *flightTimeEnv) seed(f models.Flight) uuid.UUID {
	f.ID = uuid.New()
	f.UserID = e.userID
	if f.Date.IsZero() {
		f.Date = time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	}
	if f.AircraftReg == "" {
		f.AircraftReg, f.AircraftType = "N12345", "C172"
	}
	e.repo.flights[f.ID] = &f
	return f.ID
}

func (e *flightTimeEnv) put(t *testing.T, id uuid.UUID, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c := authenticatedContext(w, e.userID)
	c.Request = httptest.NewRequest(http.MethodPut, "/flights/"+id.String(), bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")
	e.h.UpdateFlight(c, generated.FlightId(id))
	return w
}

func (e *flightTimeEnv) post(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c := authenticatedContext(w, e.userID)
	c.Request = httptest.NewRequest(http.MethodPost, "/flights", bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")
	e.h.CreateFlight(c)
	return w
}

func errorMessage(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body.Error + body.Message
}

func intp(v int) *int { return &v }

func hobbsFlight() models.Flight {
	dep, arr := "EDDF", "EDDF"
	return models.Flight{FlightTimeMethod: models.FlightTimeHobbs, HobbsStartTenths: intp(15234), HobbsEndTenths: intp(15247),
		TotalTime: 78, IsPIC: true, PICTime: 78, DepartureICAO: &dep, ArrivalICAO: &arr, AllLandings: 1, LandingsDay: 1, TakeoffsDay: 1}
}

func enteredFlight() models.Flight {
	f := hobbsFlight()
	f.FlightTimeMethod, f.HobbsStartTenths, f.HobbsEndTenths = models.FlightTimeManual, nil, nil
	f.ManualTotalTime, f.TotalTime, f.PICTime = intp(90), 90, 90
	return f
}

func TestUpdateFlight_TotalTimeSetsEnteredTotal(t *testing.T) {
	t.Run("entered flight takes a new totalTime", func(t *testing.T) {
		e := newFlightTimeEnv(t)
		id := e.seed(enteredFlight())
		w := e.put(t, id, `{"totalTime":100}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		f := e.repo.flights[id]
		require.Equal(t, 100, f.TotalTime)
		require.Equal(t, 100, *f.ManualTotalTime)
		require.Equal(t, models.FlightTimeManual, f.FlightTimeMethod)
	})
	t.Run("Hobbs flight keeps method and readings with an entered total", func(t *testing.T) {
		e := newFlightTimeEnv(t)
		id := e.seed(hobbsFlight())
		w := e.put(t, id, `{"totalTime":90}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		f := e.repo.flights[id]
		require.Equal(t, 90, f.TotalTime)
		require.Equal(t, 90, *f.ManualTotalTime)
		require.Equal(t, models.FlightTimeHobbs, f.FlightTimeMethod)
		require.Equal(t, 15234, *f.HobbsStartTenths)
		require.Equal(t, 15247, *f.HobbsEndTenths)
	})
	t.Run("echoed totalTime changes nothing", func(t *testing.T) {
		e := newFlightTimeEnv(t)
		id := e.seed(hobbsFlight())
		w := e.put(t, id, `{"totalTime":78,"remarks":"echo"}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Nil(t, e.repo.flights[id].ManualTotalTime)
		require.Equal(t, 78, e.repo.flights[id].TotalTime)
	})
	t.Run("totalTime matching updated readings is not an entered total", func(t *testing.T) {
		e := newFlightTimeEnv(t)
		id := e.seed(hobbsFlight())
		w := e.put(t, id, `{"hobbsEndTenths":15249,"totalTime":90}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Nil(t, e.repo.flights[id].ManualTotalTime)
		require.Equal(t, 90, e.repo.flights[id].TotalTime)
	})
	t.Run("block times on a Hobbs flight are stored and keep the total", func(t *testing.T) {
		e := newFlightTimeEnv(t)
		id := e.seed(hobbsFlight())
		w := e.put(t, id, `{"offBlockTime":"08:00","onBlockTime":"12:00"}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		f := e.repo.flights[id]
		require.Equal(t, "08:00", *f.OffBlockTime)
		require.Equal(t, "12:00", *f.OnBlockTime)
		require.Equal(t, 78, f.TotalTime)
	})
	t.Run("legacy block flight keeps block times over totalTime", func(t *testing.T) {
		e := newFlightTimeEnv(t)
		f := hobbsFlight()
		f.FlightTimeMethod, f.HobbsStartTenths, f.HobbsEndTenths = "", nil, nil
		f.OffBlockTime, f.OnBlockTime, f.TotalTime, f.PICTime = strPtr("08:00"), strPtr("10:00"), 120, 120
		id := e.seed(f)
		w := e.put(t, id, `{"onBlockTime":"11:00","totalTime":999}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, 180, e.repo.flights[id].TotalTime)
		require.Nil(t, e.repo.flights[id].ManualTotalTime)
		w = e.put(t, id, `{"totalTime":83}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, 83, e.repo.flights[id].TotalTime)
		require.Nil(t, e.repo.flights[id].ManualTotalTime)
	})
}

func TestUpdateFlight_EchoedEnteredPair(t *testing.T) {
	t.Run("full echo of an entered flight", func(t *testing.T) {
		e := newFlightTimeEnv(t)
		id := e.seed(enteredFlight())
		w := e.put(t, id, `{"flightTimeMethod":"manual","manualTotalTime":90,"totalTime":90,"remarks":"x"}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	})
	t.Run("passenger echo with stored totalTime 0", func(t *testing.T) {
		f := enteredFlight()
		f.IsPassenger, f.TotalTime, f.PICTime, f.IsPIC = true, 0, 0, false
		var req generated.UpdateFlightJSONRequestBody
		require.NoError(t, json.Unmarshal([]byte(`{"flightTimeMethod":"manual","manualTotalTime":90,"totalTime":0}`), &req))
		require.NoError(t, applyFlightTimeUpdate(&f, &req))
		require.Equal(t, 90, *f.ManualTotalTime)
	})
	t.Run("passenger echo of the entered minutes as totalTime", func(t *testing.T) {
		f := enteredFlight()
		f.IsPassenger, f.TotalTime, f.PICTime, f.IsPIC = true, 0, 0, false
		var req generated.UpdateFlightJSONRequestBody
		require.NoError(t, json.Unmarshal([]byte(`{"manualTotalTime":100,"totalTime":90}`), &req))
		require.NoError(t, applyFlightTimeUpdate(&f, &req))
		require.Equal(t, 100, *f.ManualTotalTime)
	})
	t.Run("changing both to different values is a conflict", func(t *testing.T) {
		e := newFlightTimeEnv(t)
		id := e.seed(hobbsFlight())
		w := e.put(t, id, `{"manualTotalTime":83,"totalTime":90}`)
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Contains(t, errorMessage(t, w), errTotalTimeConflict.Error())
	})
	t.Run("new entered total with an echoed totalTime", func(t *testing.T) {
		e := newFlightTimeEnv(t)
		id := e.seed(hobbsFlight())
		w := e.put(t, id, `{"manualTotalTime":83,"totalTime":78}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, 83, e.repo.flights[id].TotalTime)
	})
	t.Run("clearing the entered total with the source total", func(t *testing.T) {
		e := newFlightTimeEnv(t)
		f := hobbsFlight()
		f.ManualTotalTime, f.TotalTime, f.PICTime = intp(90), 90, 90
		id := e.seed(f)
		w := e.put(t, id, `{"manualTotalTime":null,"totalTime":78}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, 78, e.repo.flights[id].TotalTime)
	})
}

func TestUpdateFlight_ClockRemovalWithoutPolicy(t *testing.T) {
	withClocks := func() models.Flight {
		f := hobbsFlight()
		f.OffBlockTime, f.OnBlockTime = strPtr("02:00"), strPtr("04:00")
		f.NightTime = 78
		return f
	}
	t.Run("legacy request clears the clocks", func(t *testing.T) {
		e := newFlightTimeEnv(t)
		id := e.seed(withClocks())
		w := e.put(t, id, `{"offBlockTime":null,"onBlockTime":null}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		f := e.repo.flights[id]
		require.Nil(t, f.OffBlockTime)
		require.Nil(t, f.OnBlockTime)
		require.Equal(t, 78, f.TotalTime)
		require.Equal(t, 78, f.NightTime)
		require.False(t, f.NightTimeOverride)
	})
	t.Run("with a time source field the policy is required", func(t *testing.T) {
		e := newFlightTimeEnv(t)
		id := e.seed(withClocks())
		w := e.put(t, id, `{"offBlockTime":null,"hobbsEndTenths":15249}`)
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Contains(t, errorMessage(t, w), flightcalc.ErrClockTimePolicyRequired.Error())
	})
	t.Run("an unknown policy has a fixed message", func(t *testing.T) {
		e := newFlightTimeEnv(t)
		id := e.seed(withClocks())
		w := e.put(t, id, `{"offBlockTime":null,"clockTimePolicy":"keep"}`)
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Contains(t, errorMessage(t, w), flightcalc.ErrInvalidClockTimePolicy.Error())
	})
}

func TestUpdateFlight_LockedBeforeValidation(t *testing.T) {
	for _, body := range []string{
		`{"offBlockTime":null,"hobbsEndTenths":15249}`,
		`{"isSimulator":true,"overridePicTime":10}`,
		`{"manualTotalTime":83,"totalTime":90}`,
		`{"flightTimeMethod":"bogus"}`,
	} {
		t.Run(body, func(t *testing.T) {
			e := newFlightTimeEnv(t)
			f := hobbsFlight()
			f.OffBlockTime, f.OnBlockTime = strPtr("02:00"), strPtr("04:00")
			sig := uuid.New()
			f.SignatureID = &sig
			id := e.seed(f)
			w := e.put(t, id, body)
			require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		})
	}
}

func TestUpdateFlight_SessionConversionNamesFields(t *testing.T) {
	for name, seed := range map[string]func() models.Flight{"hobbs": hobbsFlight, "entered": enteredFlight} {
		t.Run(name, func(t *testing.T) {
			e := newFlightTimeEnv(t)
			id := e.seed(seed())
			w := e.put(t, id, `{"isSimulator":true}`)
			require.Equal(t, http.StatusBadRequest, w.Code)
			require.Equal(t, models.ErrSessionTimeSource.Error(), errorMessage(t, w))
		})
	}
	var req generated.UpdateFlightJSONRequestBody
	require.NoError(t, json.Unmarshal([]byte(`{"isSimulator":true,"flightTimeMethod":"block","hobbsStartTenths":null,"hobbsEndTenths":null,"manualTotalTime":null}`), &req))
	f := hobbsFlight()
	f.IsSimulator = true
	require.NoError(t, applyFlightTimeUpdate(&f, &req))
}

func TestFlightClockFormats(t *testing.T) {
	for _, value := range []string{"14:15:00.000", "14:15:00.5", "14:15:00Z", "14:15:00+02"} {
		t.Run(value, func(t *testing.T) {
			e := newFlightTimeEnv(t)
			body := fmt.Sprintf(`{"date":"2026-11-14","aircraftReg":"N12345","aircraftType":"C172","departureIcao":"EDDF","arrivalIcao":"EDDF","landings":1,"offBlockTime":"14:00:00.000","onBlockTime":"16:00","departureTime":%q,"arrivalTime":%q}`, value, value)
			w := e.post(t, body)
			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			var created generated.Flight
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
			require.Equal(t, 120, created.TotalTime)
			stored := e.repo.flights[uuid.UUID(created.Id)]
			require.Equal(t, "14:15:00", *stored.DepartureTime)
			require.Equal(t, "14:00:00", *stored.OffBlockTime)

			id := e.seed(hobbsFlight())
			w = e.put(t, id, fmt.Sprintf(`{"departureTime":%q,"offBlockTime":%q}`, value, value))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, "14:15:00", *e.repo.flights[id].DepartureTime)
		})
	}
	e := newFlightTimeEnv(t)
	w := e.post(t, `{"date":"2026-11-14","aircraftReg":"N12345","aircraftType":"C172","departureIcao":"EDDF","arrivalIcao":"EDDF","landings":1,"offBlockTime":"14:00","onBlockTime":"14:00"}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Equal(t, "Invalid block times format", errorMessage(t, w))
}

func TestFlightDurationBound(t *testing.T) {
	e := newFlightTimeEnv(t)
	w := e.post(t, `{"date":"2026-11-14","aircraftReg":"N12345","aircraftType":"C172","departureIcao":"EDDF","arrivalIcao":"EDDF","landings":1,"flightTimeMethod":"hobbs","hobbsStartTenths":15234,"hobbsEndTenths":15484}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Equal(t, models.ErrFlightTimeTooLong.Error(), errorMessage(t, w))
	w = e.post(t, `{"date":"2026-11-14","aircraftReg":"N12345","aircraftType":"C172","departureIcao":"EDDF","arrivalIcao":"EDDF","landings":1,"flightTimeMethod":"hobbs","hobbsStartTenths":15234,"hobbsEndTenths":15474}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	id := e.seed(enteredFlight())
	w = e.put(t, id, `{"manualTotalTime":1441}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Equal(t, models.ErrFlightTimeTooLong.Error(), errorMessage(t, w))
	w = e.put(t, id, `{"totalTime":1500}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Equal(t, models.ErrFlightTimeTooLong.Error(), errorMessage(t, w))
}

func TestFlightTimeErrorMessages(t *testing.T) {
	require.ErrorIs(t, flightcalc.ApplyClockRemovalPolicy(&models.Flight{}, ""), flightcalc.ErrClockTimePolicyRequired)
	require.ErrorIs(t, flightcalc.ApplyClockRemovalPolicy(&models.Flight{}, "x"), flightcalc.ErrInvalidClockTimePolicy)
	wrapped := fmt.Errorf("resolve: %w", models.ErrHobbsOrder)
	require.Equal(t, models.ErrHobbsOrder.Error(), flightTimeErrorMessage(wrapped))
	_, err := flightcalc.CalculateBlockTime("25:99", "10:00")
	require.Equal(t, "Invalid block times format", flightTimeErrorMessage(err))
	require.Equal(t, "Invalid flight time", flightTimeErrorMessage(fmt.Errorf("pq: secret detail")))
}
