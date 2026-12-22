package main

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func gzipped(t *testing.T, text string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, err := w.Write([]byte(text))
	if err != nil || w.Close() != nil {
		t.Fatal("cannot compress")
	}
	return b.Bytes()
}

// refMessage is a message of an aircraft known by address, tail or both.
func refMessage(icao, tail string) APMessage {
	return APMessage{ACARSProcessorPrefix + "ICAO": icao, ACARSProcessorPrefix + "TailCode": tail}
}

func TestAircraftDB(t *testing.T) {
	smallFiles(t)
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{ReferenceDataDirectory: t.TempDir()}})
	file := gzipped(t, "000001;;;10;;;Only a remark;\nABC123;N00001;C680;1001;MADE UP JET;1999;A MADE UP PERSON;\n")
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(file) }
	for _, owner := range []bool{false, true} {
		s := newStore()
		a := AircraftDBAnnotator{Enabled: true, URL: f.URL, IncludeOwner: owner}
		a.start(s)
		waitFor(t, "the database", func() bool { return a.data(s).get() != nil })
		for _, m := range []APMessage{refMessage("ABC123", ""), refMessage("", ".N00001")} {
			got, err := a.Annotate(s, m)
			if err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]any{
				"Registration": "N00001", "ICAO": "ABC123", "TypeCode": "C680", "Description": "MADE UP JET",
				"Year": "1999", "Military": true, "Interesting": false, "LADD": true,
			} {
				if got[a.Name()+"."+key] != want {
					t.Errorf("owner %v: %s = %v, want %v", owner, key, got[a.Name()+"."+key], want)
				}
			}
			if _, ok := got[a.Name()+".Owner"]; ok != owner {
				t.Errorf("owner %v: the owner is there: %v", owner, ok)
			}
		}
		if got, _ := a.Annotate(s, refMessage("FFFFFF", "N99999")); len(got) != 2 {
			t.Errorf("an unknown aircraft got %v", got)
		}
		s.close()
	}
}

func TestAircraftDBRefusesAPartialFile(t *testing.T) {
	smallFiles(t)
	aircraftDBMinAircraft = 2
	path := filepath.Join(t.TempDir(), "aircraft.csv.gz")
	if err := os.WriteFile(path, gzipped(t, "ABC123;N00001;C680;00;MADE UP JET;1999;;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readAircraftDB(path, false); err == nil || !strings.Contains(err.Error(), "too few aircraft") {
		t.Errorf("%v", err)
	}
}

// Without the data, messages pass as they are.
func TestAircraftDBDownloadFailureIsANoOp(t *testing.T) {
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{ReferenceDataDirectory: t.TempDir()}})
	f := answers(t, 500, "")
	s := newStore()
	defer s.close()
	a := AircraftDBAnnotator{Enabled: true, URL: f.URL}
	a.start(s)
	waitFor(t, "the request", func() bool { return len(f.all()) > 0 })
	if got, err := a.Annotate(s, refMessage("ABC123", "N00001")); err != nil || len(got) != 2 {
		t.Errorf("%v %v", got, err)
	}
}
