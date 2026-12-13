package importtemplate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// suggestGolden is Suggest output captured from commit 580c2bb, before the
// flight-time source fields existed.
type suggestGolden struct {
	Probes    []string `json:"probes"`
	Templates map[string]struct {
		Own        []string          `json:"own"`
		Single     map[string]string `json:"single"`
		OwnSuggest [][2]string       `json:"ownSuggest"`
		AllSuggest [][2]string       `json:"allSuggest"`
	} `json:"templates"`
}

// ninerlogNewFields are the fields only NINERLOG_CSV may newly suggest.
var ninerlogNewFields = map[string]bool{
	string(FieldFlightTimeMethod): true, string(FieldHobbsStart): true, string(FieldHobbsEnd): true,
	string(FieldManualTotalTime): true, string(FieldPICTime): true, string(FieldDualTime): true,
	string(FieldPICTimeOverride): true, string(FieldDualTimeOverride): true,
}

func suggestPairs(ms []Mapping) [][2]string {
	out := [][2]string{}
	for _, m := range ms {
		out = append(out, [2]string{m.SourceColumn, string(m.TargetField)})
	}
	return out
}

func withoutNewFields(pairs [][2]string) [][2]string {
	out := [][2]string{}
	for _, p := range pairs {
		if !ninerlogNewFields[p[1]] {
			out = append(out, p)
		}
	}
	return out
}

func TestSuggestMatchesPreFlightTimeSourceOutput(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "suggest_premerge.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden suggestGolden
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	if len(golden.Templates) != len(All()) {
		t.Errorf("golden has %d templates, registry has %d", len(golden.Templates), len(All()))
	}
	for id, want := range golden.Templates {
		tpl := ByID(id)
		if tpl == nil {
			t.Errorf("template %s missing", id)
			continue
		}
		ninerlog := id == ninerlogTemplate.ID
		for _, h := range golden.Probes {
			var got string
			if ms := tpl.Suggest([]string{h}); len(ms) > 0 {
				got = string(ms[0].TargetField)
			}
			prev, had := want.Single[h]
			if got == prev {
				continue
			}
			if ninerlog && !had && ninerlogNewFields[got] {
				continue
			}
			t.Errorf("%s: Suggest(%q) = %q, was %q", id, h, got, prev)
		}
		own, all := suggestPairs(tpl.Suggest(want.Own)), suggestPairs(tpl.Suggest(golden.Probes))
		if ninerlog {
			own, all = withoutNewFields(own), withoutNewFields(all)
		}
		if !reflect.DeepEqual(own, want.OwnSuggest) {
			t.Errorf("%s: Suggest(own headers) = %v, was %v", id, own, want.OwnSuggest)
		}
		if !reflect.DeepEqual(all, want.AllSuggest) {
			t.Errorf("%s: Suggest(all probes) = %v, was %v", id, all, want.AllSuggest)
		}
	}
}

func TestNinerlogSuggestsStandardCSVFlightTimeHeaders(t *testing.T) {
	want := map[string]Field{
		"FlightTimeMethod": FieldFlightTimeMethod, "HobbsStart": FieldHobbsStart, "HobbsEnd": FieldHobbsEnd,
		"ManualTotalTime": FieldManualTotalTime, "PICEntered": FieldPICTime, "DualEntered": FieldDualTime,
		"PICTimeOverride": FieldPICTimeOverride, "DualTimeOverride": FieldDualTimeOverride,
	}
	for h, f := range want {
		got := ninerlogTemplate.Suggest([]string{h})
		if len(got) != 1 || got[0].TargetField != f {
			t.Errorf("NINERLOG_CSV Suggest(%q) = %+v, want %s", h, got, f)
		}
		for _, tpl := range All() {
			if tpl.ID == ninerlogTemplate.ID {
				continue
			}
			if got := tpl.Suggest([]string{h}); len(got) > 0 {
				t.Errorf("%s Suggest(%q) = %+v, want none", tpl.ID, h, got)
			}
		}
	}
}
