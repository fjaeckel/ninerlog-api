package handlers

import (
	"testing"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
)

func analyticsAirport(icao, name string, lat, lon float64, flights int) generated.AnalyticsAirportRow {
	return generated.AnalyticsAirportRow{
		Icao:      icao,
		Name:      strPtr(name),
		Latitude:  f64Ptr(lat),
		Longitude: f64Ptr(lon),
		Flights:   flights,
	}
}

func homeTestAnalytics() generated.FlightAnalytics {
	return generated.FlightAnalytics{
		ByAirport: []generated.AnalyticsAirportRow{
			analyticsAirport("EDNY", "Friedrichshafen", 47.6713, 9.5115, 40),
			analyticsAirport("KPAO", "Palo Alto", 37.4611, -122.1150, 12),
			analyticsAirport("LIRF", "Rome Fiumicino", 41.8003, 12.2389, 5),
		},
	}
}

func TestApplyAirportRecords_MostVisitedWhenUnset(t *testing.T) {
	for name, home := range map[string]*string{"nil": nil, "empty": strPtr("")} {
		t.Run(name, func(t *testing.T) {
			out := homeTestAnalytics()
			applyAirportRecords(&out, home)

			rec := out.Records
			if rec.HomeBase == nil || *rec.HomeBase != "EDNY" {
				t.Fatalf("homeBase = %v, want EDNY", rec.HomeBase)
			}
			if rec.HomeBaseSource == nil || string(*rec.HomeBaseSource) != "mostVisited" {
				t.Errorf("homeBaseSource = %v, want mostVisited", rec.HomeBaseSource)
			}
			if rec.HomeBaseName == nil || *rec.HomeBaseName != "Friedrichshafen" {
				t.Errorf("homeBaseName = %v, want Friedrichshafen", rec.HomeBaseName)
			}
			if rec.FarthestAirport == nil || rec.FarthestAirport.Icao != "KPAO" {
				t.Errorf("farthestAirport = %v, want KPAO measured from EDNY", rec.FarthestAirport)
			}
		})
	}
}

func TestApplyAirportRecords_SettingOverridesMostVisited(t *testing.T) {
	out := homeTestAnalytics()
	applyAirportRecords(&out, strPtr("kpao"))

	rec := out.Records
	if rec.HomeBase == nil || *rec.HomeBase != "KPAO" {
		t.Fatalf("homeBase = %v, want KPAO", rec.HomeBase)
	}
	if rec.HomeBaseSource == nil || string(*rec.HomeBaseSource) != "setting" {
		t.Errorf("homeBaseSource = %v, want setting", rec.HomeBaseSource)
	}
	if rec.HomeBaseName == nil || *rec.HomeBaseName != "Palo Alto" {
		t.Errorf("homeBaseName = %v, want Palo Alto", rec.HomeBaseName)
	}
	if rec.FarthestAirport == nil || rec.FarthestAirport.Icao != "LIRF" {
		t.Fatalf("farthestAirport = %v, want LIRF measured from KPAO", rec.FarthestAirport)
	}
	if rec.FarthestAirportNm == nil || *rec.FarthestAirportNm < 5300 {
		t.Errorf("farthestAirportNm = %v, want the KPAO–LIRF distance", rec.FarthestAirportNm)
	}
}

func TestApplyAirportRecords_SettingWithoutPosition(t *testing.T) {
	out := homeTestAnalytics()
	applyAirportRecords(&out, strPtr("ZZZZ"))

	rec := out.Records
	if rec.HomeBase == nil || *rec.HomeBase != "ZZZZ" {
		t.Fatalf("homeBase = %v, want ZZZZ", rec.HomeBase)
	}
	if rec.HomeBaseSource == nil || string(*rec.HomeBaseSource) != "setting" {
		t.Errorf("homeBaseSource = %v, want setting", rec.HomeBaseSource)
	}
	if rec.FarthestAirport == nil || rec.FarthestAirport.Icao != "KPAO" {
		t.Errorf("farthestAirport = %v, want KPAO measured from the most-visited airport", rec.FarthestAirport)
	}
}

func TestApplyAirportRecords_EmptyLogbookWithSetting(t *testing.T) {
	out := generated.FlightAnalytics{}
	applyAirportRecords(&out, strPtr("EDNY"))

	if out.Records.HomeBase == nil || *out.Records.HomeBase != "EDNY" {
		t.Fatalf("homeBase = %v, want EDNY", out.Records.HomeBase)
	}
	if out.Records.FarthestAirport != nil {
		t.Errorf("farthestAirport = %v, want nil with no flights", out.Records.FarthestAirport.Icao)
	}
}

func TestApplyAirportRecords_EmptyLogbookUnset(t *testing.T) {
	out := generated.FlightAnalytics{}
	applyAirportRecords(&out, nil)

	if out.Records.HomeBase != nil || out.Records.HomeBaseSource != nil {
		t.Errorf("homeBase = %v (%v), want nil", out.Records.HomeBase, out.Records.HomeBaseSource)
	}
}
