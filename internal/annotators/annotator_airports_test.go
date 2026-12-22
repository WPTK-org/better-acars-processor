package annotators

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// Invented texts in the shapes messages take.
func TestAirportsInText(t *testing.T) {
	s := core.NewStore()
	for _, tc := range []struct {
		text string
		iata bool
		want string
	}{
		{"FPN/RP:DA:KJFK:AA:EGLL:CR:KJFKEGLL", false, "KJFK EGLL"},
		{"POSRPT 1/1 KMCO/KCAK .N00001", false, "KMCO KCAK"},
		{"ROUTE KJFK-EGLL", false, "KJFK EGLL"},
		// Registrations and noise are not codes.
		{"N00001 C-FZWS 7-NZMS xKJFKy KJFK1", false, ""},
		// English words need a word such as DEST.
		{"LAV WILL NOT FLUSH, SAME AS PACK 2", false, ""},
		{"DEST WILL", false, "WILL"},
		{"DISP MSG KMIA", false, "KMIA"},
		{"DEST ATL ETA 1200", false, ""},
		{"DEST ATL ETA 1200", true, "KATL"},
		{"WE ARE AT ATL", true, ""},
		{"ETA FOR ARR PAX", true, ""},
		{"KJFK KJFK", false, "KJFK"},
		// Avionics, though airports too.
		{"SATC DATA LOST, FWCS FAULT", false, ""},
		{"DEST SATC", false, "SATC"},
		{"AEZ EDAD ZAZ FACF", false, ""},
	} {
		var got []string
		for _, a := range airportsIn(s, tc.text, tc.iata) {
			got = append(got, a.ICAO)
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%q (IATA %v): %v, want %q", tc.text, tc.iata, got, tc.want)
		}
	}
}

func TestAirportsAnnotator(t *testing.T) {
	a := AirportsAnnotator{Enabled: true}
	got, err := a.Annotate(core.NewStore(), core.APMessage{core.ACARSProcessorPrefix + "MessageText": "KJFK/EGLL"})
	if err != nil || got[a.Name()+".ICAO"] != "KJFK, EGLL" || got[a.Name()+".IATA"] != "JFK, LHR" ||
		!strings.Contains(got[a.Name()+".Names"].(string), "Heathrow") {
		t.Errorf("%v %v", got, err)
	}
}
