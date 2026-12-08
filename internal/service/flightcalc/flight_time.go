package flightcalc

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
)

var ErrBlockTimesMissing = errors.New("both block timestamps are required")

// ResolveFlightMinutes derives the total from an explicit duration or the saved source.
func ResolveFlightMinutes(f *models.Flight) (int, error) {
	if err := f.ValidateHobbsObservations(); err != nil {
		return 0, err
	}
	if f.ManualTotalTime != nil {
		if *f.ManualTotalTime <= 0 || *f.ManualTotalTime > 2147483647 {
			return 0, models.ErrManualTime
		}
		return *f.ManualTotalTime, nil
	}
	switch models.EffectiveFlightTimeMethod(f.FlightTimeMethod) {
	case models.FlightTimeManual:
		return 0, models.ErrManualTime
	case models.FlightTimeHobbs:
		return models.HobbsMinutes(f.HobbsStartTenths, f.HobbsEndTenths)
	case models.FlightTimeBlock:
		if f.OffBlockTime == nil || *f.OffBlockTime == "" || f.OnBlockTime == nil || *f.OnBlockTime == "" {
			return 0, ErrBlockTimesMissing
		}
		return CalculateBlockTime(*f.OffBlockTime, *f.OnBlockTime)
	default:
		return 0, models.ErrFlightTimeMethod
	}
}

// CalculateBlockTime computes total block time in minutes from off-block and on-block time strings (HH:MM:SS).
// Handles overnight flights (on-block before off-block crosses midnight).
func CalculateBlockTime(offBlock, onBlock string) (int, error) {
	offT, err := time.Parse("15:04:05", offBlock)
	if err != nil {
		// Try HH:MM format as well
		offT, err = time.Parse("15:04", offBlock)
		if err != nil {
			return 0, fmt.Errorf("invalid off-block time format: %s", offBlock)
		}
	}
	onT, err := time.Parse("15:04:05", onBlock)
	if err != nil {
		onT, err = time.Parse("15:04", onBlock)
		if err != nil {
			return 0, fmt.Errorf("invalid on-block time format: %s", onBlock)
		}
	}

	duration := onT.Sub(offT)
	if duration < 0 {
		// Overnight: add 24 hours
		duration += 24 * time.Hour
	}
	if duration == 0 {
		return 0, fmt.Errorf("off-block and on-block times cannot be identical")
	}

	minutes := int(math.Round(duration.Minutes()))
	return minutes, nil
}

// ApplyClockRemovalPolicy preserves recorded values or permits recalculation.
func ApplyClockRemovalPolicy(f *models.Flight, policy string) error {
	switch policy {
	case "preserve":
		f.NightTimeOverride = true
		f.TakeoffsDayOverride, f.TakeoffsNightOverride = true, true
		f.LandingsDayOverride, f.LandingsNightOverride = true, true
	case "recalculate":
		if !f.NightTimeOverride {
			f.NightTime = 0
		}
	case "":
		return errors.New("review clock-derived values before removing timestamps: choose preserve or recalculate")
	default:
		return errors.New("invalid clock time policy")
	}
	return nil
}
