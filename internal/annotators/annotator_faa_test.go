package annotators_test

import (
	"archive/zip"
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// faaZip makes a registry zip in the FAA's layout, with invented aircraft.
func faaZip(t *testing.T, masterHeader string) []byte {
	t.Helper()
	return faaZipOf(t, masterHeader, "1AB  ,123 ,XYZ0001,A MADE UP PERSON ,1 SECRET STREET,NOWHERE,ZZ,1999,4,ABC123    ,\r\n")
}

// faaZipOf is faaZip with the given lines of aircraft.
func faaZipOf(t *testing.T, masterHeader, aircraft string) []byte {
	t.Helper()
	return faaZipWith(t, masterHeader, aircraft, "XYZ0001,MADE UP WORKS   ,JET 1   ,4,\r\n")
}

// faaZipWith is faaZipOf with the given lines of models.
func faaZipWith(t *testing.T, masterHeader, aircraft, models string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, text := range map[string]string{
		"MASTER.txt":  "\ufeff" + masterHeader + "\r\n" + aircraft,
		"ACFTREF.txt": "\ufeffCODE,MFR,MODEL,TYPE-ACFT,\r\n" + models,
	} {
		f, err := w.Create(name)
		if err == nil {
			_, err = f.Write([]byte(text))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// smallFiles lets a test use files of a few invented aircraft.
func smallFiles(t *testing.T) {
	t.Helper()
	faa, aircraftDB := annotators.FAAMinAircraft, annotators.AircraftDBMinAircraft
	annotators.FAAMinAircraft, annotators.AircraftDBMinAircraft = 1, 1
	t.Cleanup(func() { annotators.FAAMinAircraft, annotators.AircraftDBMinAircraft = faa, aircraftDB })
}

// A file that is cut short, or holds no usable aircraft, is refused.
func TestFAARefusesAPartialFile(t *testing.T) {
	smallFiles(t)
	row := "1AB,123,XYZ0001,A MADE UP PERSON,1 SECRET STREET,NOWHERE,ZZ,1999,4,ABC123,\r\n"
	for name, tc := range map[string]struct {
		file    []byte
		min     int
		message string
	}{
		"no address": {faaZipOf(t, faaTestHeader, strings.Replace(row, "ABC123", "", 1)), 1, "too few aircraft"},
		"too few":    {faaZipOf(t, faaTestHeader, row), 2, "too few aircraft"},
		"no models":  {faaZipWith(t, faaTestHeader, row, ""), 1, "no models"},
	} {
		annotators.FAAMinAircraft = tc.min
		path := filepath.Join(t.TempDir(), "registry.zip")
		if err := os.WriteFile(path, tc.file, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := annotators.ReadFAA(path, false); err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

const faaTestHeader = "N-NUMBER,SERIAL NUMBER,MFR MDL CODE,NAME,STREET,CITY,STATE,YEAR MFR,TYPE AIRCRAFT,MODE S CODE HEX,"

func TestFAA(t *testing.T) {
	smallFiles(t)
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{ReferenceDataDirectory: t.TempDir()}})
	file := faaZip(t, faaTestHeader)
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(file) }
	local := filepath.Join(t.TempDir(), "registry.zip")
	if err := os.WriteFile(local, file, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]annotators.FAAAnnotator{
		"downloaded": {Enabled: true, URL: f.URL},
		"owner":      {Enabled: true, URL: f.URL, IncludeOwner: true},
		"own file":   {Enabled: true, File: local},
	} {
		s := core.NewStore()
		a.Start(s)
		waitFor(t, name, func() bool { return a.Data(s).Get() != nil })
		for _, m := range []core.APMessage{refMessage("ABC123", ""), refMessage("", "N1AB")} {
			got, err := a.Annotate(s, m)
			if err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]any{
				"Registration": "N1AB", "ICAO": "ABC123", "Manufacturer": "MADE UP WORKS", "Model": "JET 1",
				"Year": "1999", "Category": "Fixed wing single engine",
			} {
				if got[a.Name()+"."+key] != want {
					t.Errorf("%s: %s = %v, want %v", name, key, got[a.Name()+"."+key], want)
				}
			}
			for _, key := range []string{"Owner", "State"} {
				if _, ok := got[a.Name()+"."+key]; ok != a.IncludeOwner {
					t.Errorf("%s: %s is there: %v", name, key, ok)
				}
			}
			for _, value := range got {
				if text, _ := value.(string); strings.Contains(text, "SECRET") || strings.Contains(text, "NOWHERE") {
					t.Errorf("%s: an address came through", name)
				}
			}
		}
		s.Close()
	}
}

// A file in another layout is refused, not half read.
func TestFAAMissingColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.zip")
	if err := os.WriteFile(path, faaZip(t, "N-NUMBER,SOMETHING ELSE"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := annotators.ReadFAA(path, false); err == nil || !strings.Contains(err.Error(), "no column") {
		t.Errorf("%v", err)
	}
}

// A quote is a character like any other: it must not swallow the rows after it.
func TestFAAQuotes(t *testing.T) {
	smallFiles(t)
	path := filepath.Join(t.TempDir(), "registry.zip")
	rows := "1AB,123,XYZ0001,\"A MADE UP,1 SECRET STREET,NOWHERE,ZZ,1999,4,ABC123,\r\n" +
		"2AB,124,XYZ0001,ANOTHER,\"2 SECRET STREET,NOWHERE,ZZ,2000,4,ABC124,\r\n" +
		// A comma too many would move every later value: the row is left out.
		"3AB,125,XYZ0001,SMITH, JOHN,3 SECRET STREET,NOWHERE,ZZ,2001,4,ABC125,\r\n" +
		"4AB,126,XYZ0001,LAST,4 SECRET STREET,NOWHERE,ZZ,2002,4,ABC126,\r\n"
	if err := os.WriteFile(path, faaZipOf(t, faaTestHeader, rows), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := annotators.ReadFAA(path, true)
	if err != nil {
		t.Fatal(err)
	}
	for icao, year := range map[string]string{"ABC123": "1999", "ABC124": "2000", "ABC125": "", "ABC126": "2002"} {
		row, _ := data.Table.Find(icao, "")
		got := ""
		if row != nil {
			got = row[2]
			if strings.Contains(strings.Join(row, " "), "SECRET") {
				t.Errorf("%s: an address came through", icao)
			}
		}
		if got != year {
			t.Errorf("%s: year %q, want %q", icao, got, year)
		}
	}
}

// A line without a registration number would otherwise be the aircraft "N".
func TestFAAWithoutARegistration(t *testing.T) {
	smallFiles(t)
	rows := "1AB,123,XYZ0001,A,1 SECRET STREET,NOWHERE,ZZ,1999,4,ABC123,\r\n" +
		"     ,124,XYZ0001,B,2 SECRET STREET,NOWHERE,ZZ,2000,4,ABC124,\r\n"
	path := filepath.Join(t.TempDir(), "registry.zip")
	if err := os.WriteFile(path, faaZipOf(t, faaTestHeader, rows), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := annotators.ReadFAA(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if row, _ := data.Table.Find("ABC124", ""); row != nil {
		t.Errorf("kept: %q", row)
	}
}
