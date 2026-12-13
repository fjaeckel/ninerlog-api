package service

import (
	"errors"
	"testing"

	"github.com/fjaeckel/ninerlog-api/internal/airports"
)

func TestNormalizeHomeAirport(t *testing.T) {
	airports.SetTestDB(map[string]airports.AirportInfo{
		"KPAO":    {ICAO: "KPAO", Name: "Palo Alto Airport", IATA: "PAO"},
		"EDDF":    {ICAO: "EDDF", Name: "Frankfurt Airport", IATA: "FRA"},
		"K5M6":    {ICAO: "K5M6", Name: "Example Field", LocalCode: "5M6"},
		"DE-0249": {ICAO: "DE-0249", Name: "Konz-Könen Glider Field"},
	})
	defer airports.SetTestDB(nil)

	for _, tc := range []struct {
		in      string
		want    string
		wantNil bool
		wantErr bool
	}{
		{in: "", wantNil: true},
		{in: "   ", wantNil: true},
		{in: " kpao ", want: "KPAO"},
		{in: "fra", want: "EDDF"},
		{in: "5M6", want: "K5M6"},
		{in: "de-0249", want: "DE-0249"},
		{in: "XQ9Z", wantErr: true},
		{in: "KOBLENZ", wantErr: true},
		{in: "ABCDEFGHIJKLMNOPQ", wantErr: true},
	} {
		got, err := NormalizeHomeAirport(tc.in)
		switch {
		case tc.wantErr:
			if !errors.Is(err, ErrUnknownAirport) {
				t.Errorf("NormalizeHomeAirport(%q) error = %v, want ErrUnknownAirport", tc.in, err)
			}
		case err != nil:
			t.Errorf("NormalizeHomeAirport(%q) error = %v", tc.in, err)
		case tc.wantNil:
			if got != nil {
				t.Errorf("NormalizeHomeAirport(%q) = %q, want nil", tc.in, *got)
			}
		case got == nil || *got != tc.want:
			t.Errorf("NormalizeHomeAirport(%q) = %v, want %s", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeHomeAirport_NoDatabase(t *testing.T) {
	airports.SetTestDB(nil)

	got, err := NormalizeHomeAirport(" kpao ")
	if err != nil || got == nil || *got != "KPAO" {
		t.Errorf("NormalizeHomeAirport without a database = %v, %v; want KPAO", got, err)
	}
}
