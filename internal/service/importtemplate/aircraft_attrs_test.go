package importtemplate

import "testing"

func TestGenericSuggestsAircraftAttributeColumns(t *testing.T) {
	cases := map[string]Field{
		"Aircraft Class":       FieldAircraftClass,
		"aircraftClass":        FieldAircraftClass,
		"Complex Aircraft":     FieldAircraftIsComplex,
		"aircraftIsComplex":    FieldAircraftIsComplex,
		"High Performance":     FieldAircraftIsHighPerformance,
		"Multi-Pilot Aircraft": FieldAircraftIsMultiPilot,
		"aircraftIsMultiPilot": FieldAircraftIsMultiPilot,
		"Tailwheel Aircraft":   FieldAircraftIsTailwheel,
	}
	for header, want := range cases {
		got := Suggest(nil, []string{header})
		if len(got) != 1 || got[0].TargetField != want {
			t.Errorf("Suggest(%q) = %+v, want %s", header, got, want)
		}
	}
}

// A multi-pilot time column keeps its auxiliary reading.
func TestGenericMultiPilotTimeStaysAuxiliary(t *testing.T) {
	headers := []string{"Multi Pilot"}
	for _, m := range Suggest(nil, headers) {
		if m.TargetField == FieldAircraftIsMultiPilot {
			t.Fatalf("%q suggested as an aircraft flag", m.SourceColumn)
		}
	}
	if aux := AuxColumns(nil, headers); aux["Multi Pilot"] != AuxMultiPilotTime {
		t.Errorf("AuxColumns = %v, want Multi Pilot as multi-pilot time", aux)
	}
}
