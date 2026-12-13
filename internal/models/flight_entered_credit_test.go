package models

import (
	"errors"
	"testing"
)

func TestValidateTimeDistribution_PICAndDualCredits(t *testing.T) {
	tests := []struct {
		name                      string
		isPIC, isDual             bool
		picOverride, dualOverride bool
		total, pic, dual          int
		want                      error
		wantOverlap               int
	}{
		{name: "legacy split without flags", total: 60, pic: 30, dual: 30, want: ErrInvalidTimeDistribution},
		{name: "legacy split as PIC only", isPIC: true, total: 60, pic: 30, dual: 30, want: ErrInvalidTimeDistribution},
		{name: "legacy split as dual only", isDual: true, total: 60, pic: 30, dual: 30, want: ErrInvalidTimeDistribution},
		{name: "legacy PIC while dual", isPIC: true, isDual: true, total: 60, pic: 60, dual: 60, wantOverlap: 60},
		{name: "entered split within total", isDual: true, picOverride: true, total: 75, pic: 30, dual: 45},
		{name: "entered split with dual override", isPIC: true, dualOverride: true, total: 75, pic: 30, dual: 45},
		{name: "entered split exceeds total", isDual: true, picOverride: true, total: 75, pic: 30, dual: 46, want: ErrInvalidTimeDistribution},
		{name: "entered overlap without declaration", picOverride: true, dualOverride: true, total: 90, pic: 66, dual: 90, want: ErrInvalidTimeDistribution},
		{name: "entered overlap declared PIC while dual", isPIC: true, isDual: true, picOverride: true, dualOverride: true, total: 90, pic: 66, dual: 90, wantOverlap: 66},
		{name: "entered PIC exceeds total", isPIC: true, isDual: true, picOverride: true, total: 75, pic: 76, dual: 75, want: ErrInvalidFunctionTime, wantOverlap: 75},
		{name: "entered dual exceeds total", isPIC: true, isDual: true, dualOverride: true, total: 75, pic: 75, dual: 76, want: ErrInvalidFunctionTime, wantOverlap: 75},
		{name: "entered PIC alone", isPIC: true, picOverride: true, total: 75, pic: 75},
		{name: "entered zero credits", picOverride: true, dualOverride: true, total: 75},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := validFlight()
			f.IsPIC, f.IsDual = tt.isPIC, tt.isDual
			f.PICTimeOverride, f.DualTimeOverride = tt.picOverride, tt.dualOverride
			f.TotalTime, f.PICTime, f.DualTime = tt.total, tt.pic, tt.dual
			if err := f.ValidateTimeDistribution(); !errors.Is(err, tt.want) {
				t.Errorf("ValidateTimeDistribution() = %v, want %v", err, tt.want)
			}
			if got := f.PICDualOverlap(); got != tt.wantOverlap {
				t.Errorf("PICDualOverlap() = %d, want %d", got, tt.wantOverlap)
			}
		})
	}
}
