package handlers

import (
	"errors"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service/flightcalc"
	"github.com/oapi-codegen/nullable"
)

func selectedFlightMinutes(f *models.Flight) (int, error) {
	for _, value := range []*string{f.OffBlockTime, f.OnBlockTime, f.DepartureTime, f.ArrivalTime} {
		if value != nil {
			if _, err := time.Parse("15:04:05", *value); err != nil {
				if _, err := time.Parse("15:04", *value); err != nil {
					return 0, errors.New("invalid block or takeoff/landing time format")
				}
			}
		}
	}
	minutes, err := flightcalc.ResolveFlightMinutes(f)
	if errors.Is(err, flightcalc.ErrBlockTimesMissing) {
		return 0, errFlightFieldsMissing
	}
	return minutes, err
}

// reviewClockRemoval applies the selected policy when saved timestamps are cleared.
func reviewClockRemoval(f *models.Flight, req *generated.UpdateFlightJSONRequestBody) error {
	method := models.EffectiveFlightTimeMethod(f.FlightTimeMethod)
	if req.FlightTimeMethod != nil {
		method = string(*req.FlightTimeMethod)
	}
	manualTotal := f.ManualTotalTime
	applyNullable(&manualTotal, req.ManualTotalTime)
	if (method == models.FlightTimeBlock && manualTotal == nil) || f.IsSimulator {
		return nil
	}
	cleared := func(old *string, update nullable.Nullable[string]) bool {
		if old == nil || *old == "" || !update.IsSpecified() {
			return false
		}
		if update.IsNull() {
			return true
		}
		v, _ := update.Get()
		return v == ""
	}
	if !cleared(f.OffBlockTime, req.OffBlockTime) && !cleared(f.OnBlockTime, req.OnBlockTime) && !cleared(f.DepartureTime, req.DepartureTime) && !cleared(f.ArrivalTime, req.ArrivalTime) {
		return nil
	}
	if req.ClockTimePolicy == nil {
		return flightcalc.ApplyClockRemovalPolicy(f, "")
	}
	return flightcalc.ApplyClockRemovalPolicy(f, string(*req.ClockTimePolicy))
}

func applyFlightTimeUpdate(f *models.Flight, req *generated.UpdateFlightJSONRequestBody) error {
	if recorded, err := req.ManualTotalTime.Get(); err == nil && req.TotalTime != nil && recorded != *req.TotalTime {
		return errors.New("totalTime conflicts with manualTotalTime; use manualTotalTime to set a recorded duration")
	}
	oldMethod := models.EffectiveFlightTimeMethod(f.FlightTimeMethod)
	f.FlightTimeMethod = oldMethod
	if req.FlightTimeMethod != nil {
		f.FlightTimeMethod = string(*req.FlightTimeMethod)
	}
	changedMethod := oldMethod != f.FlightTimeMethod
	applyNullable(&f.ManualTotalTime, req.ManualTotalTime)
	applyNullable(&f.HobbsStartTenths, req.HobbsStartTenths)
	applyNullable(&f.HobbsEndTenths, req.HobbsEndTenths)
	if f.IsSimulator {
		return f.ValidateFlightTimeSource()
	}
	if f.ManualTotalTime != nil || req.ManualTotalTime.IsSpecified() || f.FlightTimeMethod == models.FlightTimeHobbs || f.FlightTimeMethod == models.FlightTimeManual || changedMethod {
		minutes, err := selectedFlightMinutes(f)
		if err != nil {
			return err
		}
		f.TotalTime = minutes
	} else if req.OffBlockTime.IsSpecified() || req.OnBlockTime.IsSpecified() {
		if f.OffBlockTime == nil || f.OnBlockTime == nil || *f.OffBlockTime == "" || *f.OnBlockTime == "" {
			return f.ValidateFlightTimeSource()
		}
		minutes, err := selectedFlightMinutes(f)
		if err != nil {
			return err
		}
		f.TotalTime = minutes
	} else if req.TotalTime != nil {
		f.TotalTime = *req.TotalTime
	}
	return f.ValidateFlightTimeSource()
}
