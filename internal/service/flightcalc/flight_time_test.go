package flightcalc

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeClockTime(t *testing.T) {
	for in, want := range map[string]string{
		"14:15":            "14:15",
		"14:15:00":         "14:15:00",
		"14:15:00.000":     "14:15:00",
		"14:15:00.123456":  "14:15:00",
		"14:15:00Z":        "14:15:00",
		"14:15:00+02":      "14:15:00",
		"14:15:00.5-05:30": "14:15:00",
		"14:15Z":           "14:15",
		"not a time":       "not a time",
	} {
		require.Equal(t, want, NormalizeClockTime(in), in)
	}
}

func TestCalculateBlockTimeSentinels(t *testing.T) {
	minutes, err := CalculateBlockTime("14:00:00.000", "15:30Z")
	require.NoError(t, err)
	require.Equal(t, 90, minutes)
	_, err = CalculateBlockTime("x", "10:00")
	require.ErrorIs(t, err, ErrInvalidClockTime)
	_, err = CalculateBlockTime("10:00", "10:00:00")
	require.ErrorIs(t, err, ErrIdenticalBlockTimes)
}
