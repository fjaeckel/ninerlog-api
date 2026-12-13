package flightcalc

import (
	"testing"

	"github.com/fjaeckel/ninerlog-api/internal/models"
)

func TestApplyAutoCalculations_BlockTotalRecovery(t *testing.T) {
	tests := []struct {
		name      string
		method    string
		off, on   string
		total     int
		wantTotal int
	}{
		{name: "seconds truncate", off: "10:00:40", on: "11:00:10", wantTotal: 59},
		{name: "identical clocks are a full day", off: "10:00:00", on: "10:00:00", wantTotal: 1440},
		{name: "overnight", off: "23:30:00", on: "00:45:00", wantTotal: 75},
		{name: "explicit block method", method: models.FlightTimeBlock, off: "10:00:40", on: "11:00:10", wantTotal: 59},
		{name: "non-zero total kept", off: "10:00:00", on: "11:00:00", total: 50, wantTotal: 50},
		{name: "unparseable clock", off: "10:00", on: "bogus", wantTotal: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := baseFlight()
			f.FlightTimeMethod = tt.method
			f.OffBlockTime, f.OnBlockTime = strPtr(tt.off), strPtr(tt.on)
			f.TotalTime, f.PICTime = tt.total, 0
			ApplyAutoCalculations(f, "", nil)
			if f.TotalTime != tt.wantTotal {
				t.Errorf("TotalTime = %d, want %d", f.TotalTime, tt.wantTotal)
			}
		})
	}
}
