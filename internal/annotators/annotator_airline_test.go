package annotators_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestFlightNumberForms(t *testing.T) {
	a := annotators.AirlineAnnotator{Enabled: true, Codes: map[string]string{"ZZ": "zzz", "dl": "XYZ"}}
	user := map[string]string{"ZZ": "ZZZ"}
	for flight, want := range map[string][3]string{
		// in ICAO form, IATA form and the airline's name
		"DL0042": {"DAL42", "DL42", "Delta Air Lines"},
		"DAL42":  {"DAL42", "DL42", "Delta Air Lines"},
		"DAL042": {"DAL42", "DL42", "Delta Air Lines"},
		"B60001": {"JBU1", "B61", "JetBlue Airways"},
		"BA0117": {"BAW117", "BA117", "British Airways"},
		"BA12A":  {"BAW12A", "BA12A", "British Airways"},
		"ZZ0005": {"ZZZ5", "ZZ5", ""},
		"UA0000": {"UAL0", "UA0", "United Airlines"},
		"":       {},
		"N123AB": {},
		"??0001": {},
	} {
		got := annotators.FlightForms(core.NewStore(), flight, "", user)
		if [3]string{got.FlightNumberICAO, got.FlightNumberIATA, got.AirlineName} != want {
			t.Errorf("%q = %+v, want %q", flight, got, want)
		}
	}
	// The user's table goes before the data, in any case of letters.
	m := testutil.ReceivedMessage()
	m[core.ACARSProcessorPrefix+"FlightNumber"] = "DL0042"
	got, err := a.Annotate(core.NewStore(), m)
	if err != nil {
		t.Fatal(err)
	}
	if v := core.GetAPMessageCommonFieldAsString(got, "FlightNumberICAO"); v != "XYZ42" {
		t.Errorf("FlightNumberICAO = %q", v)
	}
}

// Codes may give one airline two IATA codes. The choice between them is the same
// for every message: the airline's own, or else the first by letter.
func TestTwoIATACodesForOneAirline(t *testing.T) {
	for want, codes := range map[string]map[string]string{
		"DL42": {"XX": "DAL", "DL": "DAL", "AA": "DAL", "ZZ": "DAL"},
		"XX42": {"XX": "DAL", "YY": "DAL", "ZZ": "DAL"},
	} {
		for range 50 {
			if got := annotators.FlightForms(core.NewStore(), "DAL42", "", codes).FlightNumberIATA; got != want {
				t.Fatalf("%v: %s, want %s", codes, got, want)
			}
		}
	}
}

// A code several airlines use says nothing without a choice.
func TestSharedAirlineCodeIsNotGuessed(t *testing.T) {
	data, s, shared := annotators.LoadAirlines(), core.NewStore(), 0
	for code, list := range data.ByIATA {
		if _, chosen := annotators.PreferredAirline(code); len(list) > 1 && !chosen {
			shared++
			if got := annotators.FlightForms(s, code+"1", "", nil); got != (annotators.AirlineFields{}) {
				t.Errorf("%s1 = %+v", code, got)
			}
		}
	}
	if shared == 0 {
		t.Fatal("no shared code to test with")
	}
}

func TestAirlineCodesAreChecked(t *testing.T) {
	for _, codes := range []map[string]string{{"DAL": "DAL"}, {"DL": "DL"}, {"DL": "D4L"}} {
		if info := (annotators.AirlineAnnotator{Enabled: true, Codes: codes}).Info(); len(info.Problems) == 0 {
			t.Errorf("%v: no problem reported", codes)
		}
	}
}

// Decoders put a private aircraft's registration in the flight field.
func TestRegistrationsAreNotFlights(t *testing.T) {
	a := annotators.AirlineAnnotator{Enabled: true}
	for name, tc := range map[string]struct{ tail, flight string }{
		"a US registration":     {"", "N999AP"},
		"digits only":           {"", "N12345"},
		"one letter":            {"", "N812Q"},
		"the tail code":         {"9V-ABC", "9VABC"},
		"the tail code, padded": {".B-1234", "B1234"},
	} {
		got, err := a.Annotate(core.NewStore(), testutil.FlightMessage(tc.tail, tc.flight))
		if err != nil {
			t.Fatal(err)
		}
		if v := core.GetAPMessageCommonFieldAsString(got, "FlightNumberICAO"); v != "" {
			t.Errorf("%s: %s read as flight %s", name, tc.flight, v)
		}
	}
}

func TestPreferredAirlineCodes(t *testing.T) {
	for iata, icao := range map[string]string{"SQ": "SIA", "CA": "CCA", "CZ": "CSN", "MU": "CES", "MH": "MAS", "TR": "TGW"} {
		got := annotators.FlightForms(core.NewStore(), iata+"0012", "", nil)
		if got.FlightNumberICAO != icao+"12" || got.AirlineName == "" {
			t.Errorf("%s = %+v, want %s", iata, got, icao)
		}
	}
}
