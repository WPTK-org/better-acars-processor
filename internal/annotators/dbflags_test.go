package annotators_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestDatabaseFlags(t *testing.T) {
	p := core.ACARSProcessorPrefix
	tar := func(u string) core.Annotator { return annotators.Tar1090Annotator{URL: u, DatabaseFlags: true} }
	providers := func(u string) core.Annotator {
		return annotators.ADSBProvidersAnnotator{DatabaseFlags: true, Providers: []annotators.ADSBProvider{{Name: annotators.ProviderTar1090, URL: u}}}
	}
	for name, build := range map[string]func(string) core.Annotator{"tar1090": tar, "providers": providers} {
		for flags, c := range map[string]struct {
			field                 string
			military, interesting any
		}{
			`,"dbFlags":1`: {military: true, interesting: false},
			`,"dbFlags":2`: {military: false, interesting: true},
			``:             {military: false, interesting: false},
		} {
			// The registration shows the database knows the aircraft.
			f := testutil.ServeJSON(t, `{"aircraft":[{"r":"N00001","hex":"ABC123"`+flags+`}]}`)
			m, err := build(f.URL).Annotate(core.NewStore(), testutil.ReceivedMessage())
			if err != nil {
				t.Fatal(err)
			}
			prefix := build("").Name() + "."
			if m[prefix+"Military"] != c.military || m[prefix+"Interesting"] != c.interesting {
				t.Errorf("%s %q: %v %v", name, flags, m[prefix+"Military"], m[prefix+"Interesting"])
			}
		}
		// Without flags or a registration there may be no database.
		f := testutil.ServeJSON(t, `{"aircraft":[{"hex":"ABC123"}]}`)
		m := testutil.ReceivedMessage()
		m[p+"ICAO"] = "ABC123"
		m, err := build(f.URL).Annotate(core.NewStore(), m)
		if err != nil {
			t.Fatal(err)
		}
		for key := range m {
			if strings.HasSuffix(key, ".Military") {
				t.Errorf("%s: %s was added", name, key)
			}
		}
	}
	// Off unless asked for.
	f := testutil.ServeJSON(t, `{"aircraft":[{"r":"N00001","hex":"ABC123","dbFlags":1}]}`)
	m, _ := annotators.Tar1090Annotator{URL: f.URL}.Annotate(core.NewStore(), testutil.ReceivedMessage())
	if _, ok := m["Tar1090Annotator.Military"]; ok {
		t.Error("added without DatabaseFlags")
	}
}

func TestMilitaryAndInterestingFilters(t *testing.T) {
	yes, no := true, false
	m := core.APMessage{"Tar1090Annotator.Military": true, "Tar1090Annotator.Interesting": false}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"military":        {Filter: filters.BuiltinFilter{Military: &yes}, M: m, Want: false},
		"not military":    {Filter: filters.BuiltinFilter{Military: &no}, M: m, Want: true},
		"interesting":     {Filter: filters.BuiltinFilter{Interesting: &yes}, M: m, Want: true},
		"unknown":         {Filter: filters.BuiltinFilter{Military: &yes}, M: core.APMessage{}, Want: false},
		"unknown, strict": {Filter: filters.BuiltinFilter{Military: &yes, FilterOnFailure: true}, M: core.APMessage{}, Want: true},
	})
}
