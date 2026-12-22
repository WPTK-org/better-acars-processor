package main

import (
	"strings"
	"testing"
)

func TestDatabaseFlags(t *testing.T) {
	p := ACARSProcessorPrefix
	tar := func(u string) Annotator { return Tar1090Annotator{URL: u, DatabaseFlags: true} }
	providers := func(u string) Annotator {
		return ADSBProvidersAnnotator{DatabaseFlags: true, Providers: []ADSBProvider{{Name: providerTar1090, URL: u}}}
	}
	for name, build := range map[string]func(string) Annotator{"tar1090": tar, "providers": providers} {
		for flags, c := range map[string]struct {
			field                 string
			military, interesting any
		}{
			`,"dbFlags":1`: {military: true, interesting: false},
			`,"dbFlags":2`: {military: false, interesting: true},
			``:             {military: false, interesting: false},
		} {
			// The registration shows the database knows the aircraft.
			f := serveJSON(t, `{"aircraft":[{"r":"N00001","hex":"ABC123"`+flags+`}]}`)
			m, err := build(f.URL).Annotate(newStore(), receivedMessage())
			if err != nil {
				t.Fatal(err)
			}
			prefix := build("").Name() + "."
			if m[prefix+"Military"] != c.military || m[prefix+"Interesting"] != c.interesting {
				t.Errorf("%s %q: %v %v", name, flags, m[prefix+"Military"], m[prefix+"Interesting"])
			}
		}
		// Without flags or a registration there may be no database.
		f := serveJSON(t, `{"aircraft":[{"hex":"ABC123"}]}`)
		m := receivedMessage()
		m[p+"ICAO"] = "ABC123"
		m, err := build(f.URL).Annotate(newStore(), m)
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
	f := serveJSON(t, `{"aircraft":[{"r":"N00001","hex":"ABC123","dbFlags":1}]}`)
	m, _ := Tar1090Annotator{URL: f.URL}.Annotate(newStore(), receivedMessage())
	if _, ok := m["Tar1090Annotator.Military"]; ok {
		t.Error("added without DatabaseFlags")
	}
}

func TestMilitaryAndInterestingFilters(t *testing.T) {
	yes, no := true, false
	m := APMessage{"Tar1090Annotator.Military": true, "Tar1090Annotator.Interesting": false}
	checkFilters(t, map[string]filterCase{
		"military":        {BuiltinFilter{Military: &yes}, m, false},
		"not military":    {BuiltinFilter{Military: &no}, m, true},
		"interesting":     {BuiltinFilter{Interesting: &yes}, m, true},
		"unknown":         {BuiltinFilter{Military: &yes}, APMessage{}, false},
		"unknown, strict": {BuiltinFilter{Military: &yes, FilterOnFailure: true}, APMessage{}, true},
	})
}
