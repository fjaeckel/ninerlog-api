package flightcalc

import (
	"testing"

	"github.com/fjaeckel/ninerlog-api/internal/models"
)

func TestDeclaredPICWhileDualWithEnteredCreditsSurvivesWithoutCrew(t *testing.T) {
	f := models.Flight{TotalTime: 90, IsPIC: true, IsDual: true, PICTime: 90, DualTime: 90, PICTimeOverride: true, DualTimeOverride: true}
	ApplyAutoCalculations(&f, "Pilot", nil)
	if !f.IsPIC || !f.IsDual || f.PICTime != 90 || f.DualTime != 90 {
		t.Fatalf("got isPic=%v isDual=%v pic=%d dual=%d, want PIC-while-dual 90/90", f.IsPIC, f.IsDual, f.PICTime, f.DualTime)
	}
	if err := f.ValidateTimeDistribution(); err != nil {
		t.Fatal(err)
	}

	undeclared := models.Flight{TotalTime: 90, IsPIC: true, PICTime: 90, DualTime: 0, PICTimeOverride: true}
	ApplyAutoCalculations(&undeclared, "Pilot", nil)
	if !undeclared.IsPIC || undeclared.IsDual {
		t.Fatalf("got isPic=%v isDual=%v, want PIC only", undeclared.IsPIC, undeclared.IsDual)
	}
}
