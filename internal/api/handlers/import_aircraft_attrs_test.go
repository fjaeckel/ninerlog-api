package handlers

import (
	"strings"
	"testing"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service/importtemplate"
)

func aircraftAttrMappings() map[string]generated.ImportColumnMapping {
	return map[string]generated.ImportColumnMapping{
		"Reg":       {SourceColumn: "Reg", TargetField: generated.ImportFieldAircraftReg},
		"Type":      {SourceColumn: "Type", TargetField: generated.ImportFieldAircraftType},
		"Class":     {SourceColumn: "Class", TargetField: generated.ImportFieldAircraftClass},
		"Complex":   {SourceColumn: "Complex", TargetField: generated.ImportFieldAircraftIsComplex},
		"HP":        {SourceColumn: "HP", TargetField: generated.ImportFieldAircraftIsHighPerformance},
		"MP":        {SourceColumn: "MP", TargetField: generated.ImportFieldAircraftIsMultiPilot},
		"Tailwheel": {SourceColumn: "Tailwheel", TargetField: generated.ImportFieldAircraftIsTailwheel},
	}
}

func TestCollectAircraftAttributesFromRows(t *testing.T) {
	rows := []map[string]string{
		{"Reg": "f-hbxa", "Type": "B737", "Class": "b737", "Complex": "yes", "HP": "1", "MP": "x", "Tailwheel": "no"},
		{"Reg": "F-HBXA", "Type": "B737", "Class": "A320", "Complex": "", "HP": "", "MP": "", "Tailwheel": ""},
		{"Reg": "D-EXYZ", "Type": "C172", "Class": "", "Complex": "", "HP": "", "MP": "", "Tailwheel": ""},
		{"Reg": "D-ETAIL", "Type": "J3", "Class": "", "Complex": "false", "HP": "0", "MP": "", "Tailwheel": "TRUE"},
		{"Reg": "", "Type": "PA28", "Class": "SEP_LAND", "Complex": "yes"},
	}

	got := collectAircraftAttributesFromRows(rows, aircraftAttrMappings(), nil)

	if len(got) != 2 {
		t.Fatalf("collected %d registrations, want 2: %+v", len(got), got)
	}
	b737 := got["F-HBXA"]
	if b737.class == nil || *b737.class != "B737" {
		t.Errorf("F-HBXA class = %v, want B737", b737.class)
	}
	if !b737.isComplex || !b737.isHighPerformance || !b737.isMultiPilot || b737.isTailwheel {
		t.Errorf("F-HBXA flags = %+v, want complex, high performance and multi-pilot only", b737)
	}
	cub := got["D-ETAIL"]
	if cub.class != nil || cub.isComplex || cub.isHighPerformance || cub.isMultiPilot || !cub.isTailwheel {
		t.Errorf("D-ETAIL = %+v, want tailwheel only", cub)
	}
	if _, ok := got["D-EXYZ"]; ok {
		t.Errorf("D-EXYZ has no attributes and must be omitted")
	}
}

func TestCollectAircraftAttributesFromRows_FlagSetByAnyRow(t *testing.T) {
	rows := []map[string]string{
		{"Reg": "F-HBXA", "MP": "no"},
		{"Reg": "F-HBXA", "MP": "yes"},
		{"Reg": "F-HBXA", "MP": "no"},
	}
	got := collectAircraftAttributesFromRows(rows, aircraftAttrMappings(), nil)
	if !got["F-HBXA"].isMultiPilot {
		t.Errorf("multiPilot = false, want true when any row marks it")
	}
}

func TestCollectAircraftAttributesFromRows_TrueValue(t *testing.T) {
	mappings := aircraftAttrMappings()
	oui := "Oui"
	m := mappings["Complex"]
	m.TrueValue = &oui
	mappings["Complex"] = m

	rows := []map[string]string{
		{"Reg": "F-HAAA", "Complex": "oui"},
		{"Reg": "F-HBBB", "Complex": "yes"},
	}
	got := collectAircraftAttributesFromRows(rows, mappings, nil)
	if !got["F-HAAA"].isComplex {
		t.Errorf("F-HAAA complex = false, want true for the trueValue")
	}
	if got["F-HBBB"].isComplex {
		t.Errorf("F-HBBB complex = true, want false: only the trueValue counts")
	}
}

func TestCollectAircraftAttributesFromRows_RespectsSelection(t *testing.T) {
	rows := []map[string]string{
		{"Reg": "F-HAAA", "Class": "B737"},
		{"Reg": "F-HBBB", "Class": "A320"},
	}
	got := collectAircraftAttributesFromRows(rows, aircraftAttrMappings(), func(rowIdx int) bool { return rowIdx == 2 })
	if _, ok := got["F-HAAA"]; ok {
		t.Errorf("deselected row contributed F-HAAA")
	}
	if c := got["F-HBBB"].class; c == nil || *c != "A320" {
		t.Errorf("F-HBBB class = %v, want A320", c)
	}
}

func TestCollectAircraftAttributesFromRows_NoAttributeMapping(t *testing.T) {
	mappings := map[string]generated.ImportColumnMapping{
		"Reg":  {SourceColumn: "Reg", TargetField: generated.ImportFieldAircraftReg},
		"Type": {SourceColumn: "Type", TargetField: generated.ImportFieldAircraftType},
	}
	rows := []map[string]string{{"Reg": "D-EABC", "Type": "C172"}}
	if got := collectAircraftAttributesFromRows(rows, mappings, nil); len(got) != 0 {
		t.Errorf("collected %v, want nothing without attribute mappings", got)
	}
}

func TestImportedAircraftAttrsApplyTo(t *testing.T) {
	class := "B737"
	attrs := importedAircraftAttrs{class: &class, isComplex: true, isHighPerformance: true, isMultiPilot: true}

	a := &models.Aircraft{Registration: "F-HBXA"}
	attrs.applyTo(a)
	if a.AircraftClass == nil || *a.AircraftClass != "B737" || !a.IsComplex || !a.IsHighPerformance || !a.IsMultiPilot || a.IsTailwheel {
		t.Errorf("applyTo = %+v", a)
	}

	existing := "MEJ_LAND"
	kept := &models.Aircraft{Registration: "F-HBXA", AircraftClass: &existing, IsTailwheel: true}
	attrs.applyTo(kept)
	if *kept.AircraftClass != "MEJ_LAND" {
		t.Errorf("class = %q, want an existing class kept", *kept.AircraftClass)
	}
	if !kept.IsTailwheel {
		t.Errorf("tailwheel cleared, want an existing flag kept")
	}

	var none importedAircraftAttrs
	untouched := &models.Aircraft{Registration: "D-EABC"}
	none.applyTo(untouched)
	if untouched.AircraftClass != nil || untouched.IsComplex || untouched.IsHighPerformance || untouched.IsMultiPilot || untouched.IsTailwheel {
		t.Errorf("zero attrs changed the aircraft: %+v", untouched)
	}
}

// mapImportRow must accept an aircraft attribute column without touching the flight.
func TestMapImportRow_IgnoresAircraftAttributeColumns(t *testing.T) {
	mappings := aircraftAttrMappings()
	mappings["Date"] = generated.ImportColumnMapping{SourceColumn: "Date", TargetField: generated.ImportFieldDate}
	mappings["Dep"] = generated.ImportColumnMapping{SourceColumn: "Dep", TargetField: generated.ImportFieldDepartureIcao}
	mappings["Arr"] = generated.ImportColumnMapping{SourceColumn: "Arr", TargetField: generated.ImportFieldArrivalIcao}
	mappings["Out"] = generated.ImportColumnMapping{SourceColumn: "Out", TargetField: generated.ImportFieldOffBlockTime}
	mappings["In"] = generated.ImportColumnMapping{SourceColumn: "In", TargetField: generated.ImportFieldOnBlockTime}

	row := map[string]string{
		"Date": "2026-12-08", "Reg": "F-HBXA", "Type": "B737", "Dep": "LFPG", "Arr": "EGLL",
		"Out": "08:00", "In": "09:30", "Class": "B737", "Complex": "yes", "HP": "yes", "MP": "yes",
	}
	flight, _, errs := mapImportRow(row, mappings, nil, nil)
	if len(errs) != 0 {
		t.Fatalf("errors = %v, want none", errs)
	}
	if flight.AircraftType != "B737" || *flight.AircraftReg != "F-HBXA" {
		t.Errorf("flight aircraft = %q/%q", *flight.AircraftReg, flight.AircraftType)
	}
}

// Every aircraft attribute is a member of the OpenAPI ImportField enum.
func TestAircraftAttributeFieldsAreImportFields(t *testing.T) {
	for _, f := range []importtemplate.Field{
		importtemplate.FieldAircraftClass,
		importtemplate.FieldAircraftIsComplex,
		importtemplate.FieldAircraftIsHighPerformance,
		importtemplate.FieldAircraftIsMultiPilot,
		importtemplate.FieldAircraftIsTailwheel,
	} {
		gf := generated.ImportField(f)
		if !gf.Valid() || !isAircraftAttributeField(gf) {
			t.Errorf("%q is not a valid aircraft attribute ImportField", f)
		}
	}
}

func TestCollectAircraftAttributesFromRows_SkipsOverLongClass(t *testing.T) {
	long := strings.Repeat("B", models.MaxAircraftClassLength+1)
	rows := []map[string]string{
		{"Reg": "F-HBXA", "Class": long, "MP": "yes"},
		{"Reg": "F-HBXA", "Class": "b737"},
		{"Reg": "F-HBXB", "Class": long, "MP": "yes"},
	}
	got := collectAircraftAttributesFromRows(rows, aircraftAttrMappings(), nil)
	if c := got["F-HBXA"].class; c == nil || *c != "B737" {
		t.Errorf("F-HBXA class = %v, want B737 from the row after the over-long one", c)
	}
	if c := got["F-HBXB"].class; c != nil {
		t.Errorf("F-HBXB class = %q, want none for an over-long value", *c)
	}
	if !got["F-HBXB"].isMultiPilot {
		t.Errorf("F-HBXB lost its multi-pilot flag with the over-long class")
	}
}

const airlineRosterHeader = "Date,Reg,Type,From,To,Off Block,On Block,PIC Name," +
	"Aircraft Class,Complex Aircraft,High Performance,Multi-Pilot Aircraft\n"

func TestConfirmImport_AircraftColumnsMakeFirstOfficerRowCoPilotTime(t *testing.T) {
	env := newImportConfirmEnv(t, "Mark Feld")
	csv := airlineRosterHeader +
		"2026-03-12,F-HBXA,B737,LFPG,EGLL,06:10,08:20,Erika Sommer,b737,yes,yes,yes\n"
	result, flights := env.confirm(t, []byte(csv))

	if result.ImportedCount != 1 || len(flights) != 1 {
		t.Fatalf("imported %d (stored %d), want 1; errors %+v", result.ImportedCount, len(flights), result.Errors)
	}
	ac := env.aircraftByReg("F-HBXA")
	if ac == nil || ac.AircraftClass == nil || *ac.AircraftClass != "B737" ||
		!ac.IsComplex || !ac.IsHighPerformance || !ac.IsMultiPilot || ac.IsTailwheel {
		t.Fatalf("F-HBXA created as %+v, want class B737, complex, high performance and multi-pilot", ac)
	}
	f := flights[0]
	if f.IsPassenger || f.TotalTime != 130 || f.SICTime != 130 || f.MultiPilotTime != 130 || f.PICTime != 0 {
		t.Errorf("passenger=%v total/sic/mp/pic = %d/%d/%d/%d, want 130/130/130/0",
			f.IsPassenger, f.TotalTime, f.SICTime, f.MultiPilotTime, f.PICTime)
	}
}

func TestConfirmImport_OverLongClassStillCreatesAircraft(t *testing.T) {
	env := newImportConfirmEnv(t, "Mark Feld")
	long := strings.Repeat("B", models.MaxAircraftClassLength+1)
	csv := airlineRosterHeader +
		"2026-03-12,F-HBXA,B737,LFPG,EGLL,06:10,08:20,Erika Sommer," + long + ",,,yes\n"
	result, _ := env.confirm(t, []byte(csv))

	if result.AircraftCreated == nil || *result.AircraftCreated != 1 {
		t.Fatalf("aircraftCreated = %v, want 1", result.AircraftCreated)
	}
	ac := env.aircraftByReg("F-HBXA")
	if ac == nil || ac.AircraftClass != nil || !ac.IsMultiPilot {
		t.Fatalf("F-HBXA created as %+v, want no class and multi-pilot", ac)
	}
}

func TestConfirmImport_ForeFlightAircraftTableClassWins(t *testing.T) {
	csv := "ForeFlight Logbook Import\n\nAircraft Table\n" +
		"AircraftID,TypeCode,Make,Model,Class,EngineType\n" +
		"D-AIZY,A320,Airbus,A320-214,airplane_multi_engine_land,Turbofan\n" +
		"D-AIZZ,B737,Boeing,737-800,,\n" +
		"\nFlights Table\n" +
		"Date,AircraftID,From,To,TimeOut,TimeIn,TotalTime,PIC,SIC,RosterClass,RosterMP,PilotComments\n" +
		"2026-04-02,D-AIZY,EDDF,LEPA,06:10,08:20,2.2,0.0,2.2,A320,yes,\n" +
		"2026-04-03,D-AIZZ,LEPA,EDDF,09:05,11:15,2.2,0.0,2.2,B737,yes,\n"
	env := newImportConfirmEnv(t, "Mark Feld")
	result, _ := env.confirmMapped(t, []byte(csv), []generated.ImportColumnMapping{
		{SourceColumn: "RosterClass", TargetField: generated.ImportFieldAircraftClass},
		{SourceColumn: "RosterMP", TargetField: generated.ImportFieldAircraftIsMultiPilot},
	})
	if result.ImportedCount != 2 {
		t.Fatalf("imported %d, want 2; errors %+v", result.ImportedCount, result.Errors)
	}

	tableClass := env.aircraftByReg("D-AIZY")
	if tableClass == nil || tableClass.AircraftClass == nil || *tableClass.AircraftClass != "MEJ_LAND" || !tableClass.IsMultiPilot {
		t.Errorf("D-AIZY created as %+v, want the Aircraft Table class MEJ_LAND and multi-pilot", tableClass)
	}
	rowClass := env.aircraftByReg("D-AIZZ")
	if rowClass == nil || rowClass.AircraftClass == nil || *rowClass.AircraftClass != "B737" || !rowClass.IsMultiPilot {
		t.Errorf("D-AIZZ created as %+v, want the mapped class B737 and multi-pilot", rowClass)
	}
}
