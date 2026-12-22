package main

import (
	"archive/zip"
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// faaZip makes a registry zip in the FAA's layout, with invented aircraft.
func faaZip(t *testing.T, masterHeader string) []byte {
	t.Helper()
	return faaZipOf(t, masterHeader, "1AB  ,123 ,XYZ0001,A MADE UP PERSON ,1 SECRET STREET,NOWHERE,ZZ,1999,4,ABC123    ,\r\n")
}

// faaZipOf is faaZip with the given lines of aircraft.
func faaZipOf(t *testing.T, masterHeader, aircraft string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, text := range map[string]string{
		"MASTER.txt":  "\ufeff" + masterHeader + "\r\n" + aircraft,
		"ACFTREF.txt": "\ufeffCODE,MFR,MODEL,TYPE-ACFT,\r\nXYZ0001,MADE UP WORKS   ,JET 1   ,4,\r\n",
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

const faaTestHeader = "N-NUMBER,SERIAL NUMBER,MFR MDL CODE,NAME,STREET,CITY,STATE,YEAR MFR,TYPE AIRCRAFT,MODE S CODE HEX,"

func TestFAA(t *testing.T) {
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{ReferenceDataDirectory: t.TempDir()}})
	file := faaZip(t, faaTestHeader)
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(file) }
	local := filepath.Join(t.TempDir(), "registry.zip")
	if err := os.WriteFile(local, file, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]FAAAnnotator{
		"downloaded": {Enabled: true, URL: f.URL},
		"owner":      {Enabled: true, URL: f.URL, IncludeOwner: true},
		"own file":   {Enabled: true, File: local},
	} {
		s := newStore()
		a.start(s)
		waitFor(t, name, func() bool { return a.data(s).get() != nil })
		for _, m := range []APMessage{refMessage("ABC123", ""), refMessage("", "N1AB")} {
			got, err := a.Annotate(s, m)
			if err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]any{
				"Registration": "N1AB", "ICAO": "ABC123", "Manufacturer": "MADE UP WORKS", "Model": "JET 1",
				"Year": "1999", "State": "ZZ", "Category": "Fixed wing single engine",
			} {
				if got[a.Name()+"."+key] != want {
					t.Errorf("%s: %s = %v, want %v", name, key, got[a.Name()+"."+key], want)
				}
			}
			if _, ok := got[a.Name()+".Owner"]; ok != a.IncludeOwner {
				t.Errorf("%s: the owner is there: %v", name, ok)
			}
			for _, value := range got {
				if text, _ := value.(string); strings.Contains(text, "SECRET") || strings.Contains(text, "NOWHERE") {
					t.Errorf("%s: an address came through", name)
				}
			}
		}
		s.close()
	}
}

// A file in another layout is refused, not half read.
func TestFAAMissingColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.zip")
	if err := os.WriteFile(path, faaZip(t, "N-NUMBER,SOMETHING ELSE"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readFAA(path, false); err == nil || !strings.Contains(err.Error(), "no column") {
		t.Errorf("%v", err)
	}
}

// A quote is a character like any other: it must not swallow the rows after it.
func TestFAAQuotes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.zip")
	rows := "1AB,123,XYZ0001,\"A MADE UP,1 SECRET STREET,NOWHERE,ZZ,1999,4,ABC123,\r\n" +
		"2AB,124,XYZ0001,ANOTHER,\"2 SECRET STREET,NOWHERE,ZZ,2000,4,ABC124,\r\n" +
		// A comma too many would move every later value: the row is left out.
		"3AB,125,XYZ0001,SMITH, JOHN,3 SECRET STREET,NOWHERE,ZZ,2001,4,ABC125,\r\n" +
		"4AB,126,XYZ0001,LAST,4 SECRET STREET,NOWHERE,ZZ,2002,4,ABC126,\r\n"
	if err := os.WriteFile(path, faaZipOf(t, faaTestHeader, rows), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := readFAA(path, true)
	if err != nil {
		t.Fatal(err)
	}
	for icao, year := range map[string]string{"ABC123": "1999", "ABC124": "2000", "ABC125": "", "ABC126": "2002"} {
		row, _ := data.table.find(icao, "")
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
