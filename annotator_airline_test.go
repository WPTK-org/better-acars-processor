package main

import "testing"

func TestFlightNumberForms(t *testing.T) {
	a := AirlineAnnotator{Enabled: true, Codes: map[string]string{"ZZ": "zzz", "dl": "XYZ"}}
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
		got := flightForms(newStore(), flight, user)
		if [3]string{got.FlightNumberICAO, got.FlightNumberIATA, got.AirlineName} != want {
			t.Errorf("%q = %+v, want %q", flight, got, want)
		}
	}
	// The user's table goes before the data, in any case of letters.
	m := receivedMessage()
	m[ACARSProcessorPrefix+"FlightNumber"] = "DL0042"
	got, err := a.Annotate(newStore(), m)
	if err != nil {
		t.Fatal(err)
	}
	if v := GetAPMessageCommonFieldAsString(got, "FlightNumberICAO"); v != "XYZ42" {
		t.Errorf("FlightNumberICAO = %q", v)
	}
}

// A code several airlines use says nothing without a choice.
func TestSharedAirlineCodeIsNotGuessed(t *testing.T) {
	data := loadAirlines()
	for code, list := range data.byIATA {
		if _, chosen := preferredAirline(code); len(list) > 1 && !chosen {
			if got := flightForms(newStore(), code+"1", nil); got != (airlineFields{}) {
				t.Errorf("%s1 = %+v", code, got)
			}
			return
		}
	}
	t.Fatal("no shared code to test with")
}

func TestAirlineCodesAreChecked(t *testing.T) {
	for _, codes := range []map[string]string{{"DAL": "DAL"}, {"DL": "DL"}, {"DL": "D4L"}} {
		if info := (AirlineAnnotator{Enabled: true, Codes: codes}).info(); len(info.problems) == 0 {
			t.Errorf("%v: no problem reported", codes)
		}
	}
}
