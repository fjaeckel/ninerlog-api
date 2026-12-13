package handlers

import (
	"errors"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service/flightcalc"
	"github.com/oapi-codegen/nullable"
)

// errTotalTimeConflict rejects an update that changes totalTime and
// manualTotalTime to different values.
var errTotalTimeConflict = errors.New("totalTime conflicts with manualTotalTime: send only manualTotalTime, or the same value in both")

// flightTimeErrors are the flight time sentinels whose text is the 400 message.
var flightTimeErrors = []error{
	errFlightFieldsMissing,
	errTotalTimeConflict,
	flightcalc.ErrClockTimePolicyRequired,
	flightcalc.ErrInvalidClockTimePolicy,
	models.ErrFlightTimeMethod,
	models.ErrHobbsReadings,
	models.ErrHobbsOrder,
	models.ErrHobbsMethod,
	models.ErrManualTime,
	models.ErrManualMethod,
	models.ErrHobbsTotal,
	models.ErrFlightTimeTooLong,
	models.ErrSessionTimeSource,
}

// flightTimeErrorMessage returns the fixed 400 message for a flight time error.
func flightTimeErrorMessage(err error) string {
	if errors.Is(err, flightcalc.ErrInvalidClockTime) || errors.Is(err, flightcalc.ErrIdenticalBlockTimes) {
		return "Invalid block times format"
	}
	for _, known := range flightTimeErrors {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return "Invalid flight time"
}

// normalizeClockFields applies flightcalc.NormalizeClockTime to the four
// times of day.
func normalizeClockFields(f *models.Flight) {
	for _, value := range []*string{f.OffBlockTime, f.OnBlockTime, f.DepartureTime, f.ArrivalTime} {
		if value != nil {
			*value = flightcalc.NormalizeClockTime(*value)
		}
	}
}

// selectedFlightMinutes validates the block times present and resolves the
// flight's total from its time source.
func selectedFlightMinutes(f *models.Flight) (int, error) {
	normalizeClockFields(f)
	for _, value := range []*string{f.OffBlockTime, f.OnBlockTime} {
		if value != nil && *value != "" {
			if _, err := flightcalc.ParseClockTime(*value); err != nil {
				return 0, err
			}
		}
	}
	minutes, err := flightcalc.ResolveFlightMinutes(f)
	if errors.Is(err, flightcalc.ErrBlockTimesMissing) {
		return 0, errFlightFieldsMissing
	}
	if err != nil {
		return 0, err
	}
	if f.ManualTotalTime != nil || models.EffectiveFlightTimeMethod(f.FlightTimeMethod) == models.FlightTimeHobbs {
		if err := models.CheckSourceDuration(minutes); err != nil {
			return 0, err
		}
	}
	return minutes, nil
}

// sendsTimeSource reports whether the update carries flightTimeMethod,
// manualTotalTime or a Hobbs reading.
func sendsTimeSource(req *generated.UpdateFlightJSONRequestBody) bool {
	return req.FlightTimeMethod != nil || req.ManualTotalTime.IsSpecified() ||
		req.HobbsStartTenths.IsSpecified() || req.HobbsEndTenths.IsSpecified()
}

// reviewClockRemoval applies clockTimePolicy when an update clears a saved
// time of day on a Hobbs, entered or entered-total flight. Without a policy
// the clearing proceeds with the regular auto-calculation, unless the update
// also sends a time source field (ErrClockTimePolicyRequired).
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
		if sendsTimeSource(req) {
			return flightcalc.ErrClockTimePolicyRequired
		}
		return nil
	}
	return flightcalc.ApplyClockRemovalPolicy(f, string(*req.ClockTimePolicy))
}

// storedTime is a flight's time source before an update.
type storedTime struct {
	total, sourceMinutes int
	sourceOK             bool
	manual               *int
}

func snapshotTime(f *models.Flight) storedTime {
	s := storedTime{total: f.TotalTime, manual: f.ManualTotalTime}
	if minutes, err := flightcalc.ResolveFlightMinutes(f); err == nil {
		s.sourceMinutes, s.sourceOK = minutes, true
	}
	return s
}

// echoes reports whether total equals the stored total or the stored source
// minutes.
func (s storedTime) echoes(total int) bool {
	return total == s.total || (s.sourceOK && total == s.sourceMinutes)
}

func sameMinutes(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// applyFlightTimeUpdate applies the update's time source fields and totalTime
// to f and resolves f.TotalTime.
//
// A legacy block flight (method block, no entered total, none changed by the
// request) keeps the legacy rules: both block times recompute the total,
// otherwise totalTime is stored as sent. On any other flight a totalTime that
// is neither the stored total nor the stored source minutes nor the updated
// source minutes becomes manualTotalTime; block times are stored and
// recompute the total only on a block flight without an entered total.
// Returns errTotalTimeConflict when the request changes manualTotalTime and
// sends a new totalTime that the updated source does not resolve to.
func applyFlightTimeUpdate(f *models.Flight, req *generated.UpdateFlightJSONRequestBody) error {
	if req.FlightTimeMethod != nil && !req.FlightTimeMethod.Valid() {
		return models.ErrFlightTimeMethod
	}
	stored := snapshotTime(f)
	before := *f
	oldMethod := models.EffectiveFlightTimeMethod(f.FlightTimeMethod)
	f.FlightTimeMethod = oldMethod
	if req.FlightTimeMethod != nil {
		f.FlightTimeMethod = string(*req.FlightTimeMethod)
	}
	changedMethod := oldMethod != f.FlightTimeMethod
	applyNullable(&f.ManualTotalTime, req.ManualTotalTime)
	applyNullable(&f.HobbsStartTenths, req.HobbsStartTenths)
	applyNullable(&f.HobbsEndTenths, req.HobbsEndTenths)
	manualChanged := !sameMinutes(stored.manual, f.ManualTotalTime)
	newTotal := req.TotalTime != nil && !stored.echoes(*req.TotalTime)

	if f.IsSimulator {
		if err := f.ValidateFlightTimeSource(); errors.Is(err, models.ErrHobbsMethod) || errors.Is(err, models.ErrManualMethod) {
			return models.ErrSessionTimeSource
		} else if err != nil {
			return err
		}
		return nil
	}

	if stored.manual == nil && !manualChanged && oldMethod == models.FlightTimeBlock && !changedMethod {
		return applyLegacyBlockUpdate(f, req)
	}

	if newTotal {
		if minutes, err := flightcalc.ResolveFlightMinutes(f); err != nil || minutes != *req.TotalTime {
			if manualChanged {
				*f = before
				return errTotalTimeConflict
			}
			total := *req.TotalTime
			f.ManualTotalTime = &total
		}
	}
	minutes, err := selectedFlightMinutes(f)
	if err != nil {
		return err
	}
	f.TotalTime = minutes
	return f.ValidateFlightTimeSource()
}

// applyLegacyBlockUpdate applies totalTime and block times to a block flight
// without an entered total.
func applyLegacyBlockUpdate(f *models.Flight, req *generated.UpdateFlightJSONRequestBody) error {
	normalizeClockFields(f)
	if req.OffBlockTime.IsSpecified() || req.OnBlockTime.IsSpecified() {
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
