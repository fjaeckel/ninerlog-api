package flightcalc

import (
	"errors"
	"math"
	"regexp"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
)

var (
	ErrBlockTimesMissing       = errors.New("both block timestamps are required")
	ErrInvalidClockTime        = errors.New("invalid block time format")
	ErrIdenticalBlockTimes     = errors.New("off-block and on-block times cannot be identical")
	ErrClockTimePolicyRequired = errors.New("clockTimePolicy is required when clock times are removed together with a flight time source change: choose preserve or recalculate")
	ErrInvalidClockTimePolicy  = errors.New("clockTimePolicy must be preserve or recalculate")
)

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

// CalculateBlockTime computes total block time in minutes from off-block and
// on-block times accepted by NormalizeClockTime. On-block before off-block
// crosses midnight. Returns ErrInvalidClockTime or ErrIdenticalBlockTimes.
func CalculateBlockTime(offBlock, onBlock string) (int, error) {
	offT, err := ParseClockTime(offBlock)
	if err != nil {
		return 0, err
	}
	onT, err := ParseClockTime(onBlock)
	if err != nil {
		return 0, err
	}

	duration := onT.Sub(offT)
	if duration < 0 {
		duration += 24 * time.Hour
	}
	if duration == 0 {
		return 0, ErrIdenticalBlockTimes
	}

	return int(math.Round(duration.Minutes())), nil
}

var clockTimePattern = regexp.MustCompile(`^([0-9]{1,2}:[0-9]{2}(?::[0-9]{2})?)(\.[0-9]+)?(Z|[+-][0-9]{2}(?::?[0-9]{2})?)?$`)

// NormalizeClockTime drops fractional seconds and a zone suffix from an
// HH:MM or HH:MM:SS time of day. Other values are returned unchanged.
func NormalizeClockTime(value string) string {
	m := clockTimePattern.FindStringSubmatch(value)
	if m == nil || (m[2] == "" && m[3] == "") {
		return value
	}
	if m[2] != "" && len(m[1]) <= 5 {
		return value
	}
	return m[1]
}

// ParseClockTime parses an HH:MM or HH:MM:SS time of day after
// NormalizeClockTime. Returns ErrInvalidClockTime.
func ParseClockTime(value string) (time.Time, error) {
	value = NormalizeClockTime(value)
	if t, err := time.Parse("15:04:05", value); err == nil {
		return t, nil
	}
	if t, err := time.Parse("15:04", value); err == nil {
		return t, nil
	}
	return time.Time{}, ErrInvalidClockTime
}

// ApplyClockRemovalPolicy preserves recorded values or permits recalculation.
// Returns ErrClockTimePolicyRequired for an empty policy and
// ErrInvalidClockTimePolicy for an unknown one.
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
		return ErrClockTimePolicyRequired
	default:
		return ErrInvalidClockTimePolicy
	}
	return nil
}
