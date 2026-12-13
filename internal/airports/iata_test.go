package airports

import "testing"

func setupIATATestDB() {
	SetTestDB(map[string]AirportInfo{
		"EDDF": {ICAO: "EDDF", Name: "Frankfurt Airport", IATA: "FRA", Latitude: 50.0333, Longitude: 8.5706},
		"EDDM": {ICAO: "EDDM", Name: "Munich Airport", IATA: "MUC", Latitude: 48.3538, Longitude: 11.7861},
		"KPAO": {ICAO: "KPAO", Name: "Palo Alto Airport", IATA: "PAO", LocalCode: "PAO", Latitude: 37.4611, Longitude: -122.1150},
		"XAAA": {ICAO: "XAAA", Name: "Twin One", IATA: "DUP"},
		"XAAB": {ICAO: "XAAB", Name: "Twin Two", IATA: "DUP"},
	})
}

func TestLookupIATA(t *testing.T) {
	setupIATATestDB()
	defer SetTestDB(nil)

	for _, tc := range []struct{ code, want string }{
		{"FRA", "EDDF"},
		{" muc ", "EDDM"},
		{"PAO", "KPAO"},
		{"DUP", ""},
		{"ZZZ", ""},
		{"", ""},
	} {
		got := LookupIATA(tc.code)
		switch {
		case tc.want == "" && got != nil:
			t.Errorf("LookupIATA(%q) = %s, want nil", tc.code, got.ICAO)
		case tc.want != "" && (got == nil || got.ICAO != tc.want):
			t.Errorf("LookupIATA(%q) = %v, want %s", tc.code, got, tc.want)
		}
	}
}

func TestLookupIATA_NilDB(t *testing.T) {
	SetTestDB(nil)
	if got := LookupIATA("FRA"); got != nil {
		t.Errorf("LookupIATA with nil db = %v, want nil", got)
	}
}

func TestSearch_IgnoresIATA(t *testing.T) {
	setupIATATestDB()
	defer SetTestDB(nil)

	if got := Search("MUC", 10); len(got) != 0 {
		t.Errorf("Search(MUC) = %v, want no IATA matches", got)
	}
}
