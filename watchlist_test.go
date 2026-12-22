package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Made up, in the columns plane-alert-db has.
const madeWatchlist = `$ICAO,$Registration,$Operator,$Type,$ICAO Type,#CMPG,$Tag 1,$#Tag 2,$#Tag 3,Category,$#Link
ABC123,G-ABCD,Made Up Air,Made Up 1,MU1,Mil,Tag One,Tag Two,,Other Air Forces,https://example.invalid/a
def456,,Nobody,Made Up 2,MU2,Gov,,,,Made Up Category,not a link
`

func watched(t *testing.T, a WatchlistAnnotator, s *store, icao, tail string) APMessage {
	t.Helper()
	m := APMessage{ACARSProcessorPrefix + "ICAO": icao, ACARSProcessorPrefix + "TailCode": tail}
	added, err := a.Annotate(s, m)
	if err != nil {
		t.Fatal(err)
	}
	return added
}

func TestWatchlistFromAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "list.csv")
	if err := os.WriteFile(path, []byte("\ufeff"+madeWatchlist), 0o600); err != nil {
		t.Fatal(err)
	}
	a, s := WatchlistAnnotator{Path: path}, newStore()
	defer s.close()
	const p = "WatchlistAnnotator."
	for name, c := range map[string]struct {
		icao, tail string
		hit        bool
	}{
		"by address":                 {"ABC123", "", true},
		"by tail, spelled otherwise": {"", "gabcd", true},
		"address in lower case":      {"DEF456", "", true},
		"not listed":                 {"000000", "N1", false},
	} {
		got := watched(t, a, s, c.icao, c.tail)
		if got[p+"Hit"] != c.hit {
			t.Errorf("%s: %v", name, got)
		}
	}
	got := watched(t, a, s, "ABC123", "")
	for field, want := range map[string]string{
		"Operator": "Made Up Air", "Category": "Other Air Forces", "CMPG": "Mil", "Tag1": "Tag One", "Tag2": "Tag Two",
		"Link": "https://example.invalid/a", "Credit": watchlistCredit,
	} {
		if got[p+field] != want {
			t.Errorf("%s = %q", field, got[p+field])
		}
	}
	if got := watched(t, a, s, "DEF456", ""); got[p+"Link"] != nil {
		t.Errorf("a link that is not one: %v", got[p+"Link"])
	}
	// A message with nothing to look up is not a miss.
	if got := watched(t, a, s, "", ""); len(got) != 0 {
		t.Errorf("no aircraft: %v", got)
	}
}

// Downloaded once, kept in a file, and read from there when the service is down.
func TestWatchlistFromAURL(t *testing.T) {
	f := newFakeServer(t)
	status := http.StatusOK
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(madeWatchlist))
	}
	a := WatchlistAnnotator{URL: f.URL, CacheFile: filepath.Join(t.TempDir(), "cache.csv"), RefreshHours: 1}
	for name, s := range map[string]*store{"first": newStore(), "after a restart, service down": newStore()} {
		_ = name
		if got := watched(t, a, s, "ABC123", ""); got["WatchlistAnnotator.Hit"] != true {
			t.Errorf("%v", got)
		}
		s.close()
		status = http.StatusInternalServerError
	}
	// An old copy is refreshed in the background, and close waits for it.
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(a.CacheFile, old, old); err != nil {
		t.Fatal(err)
	}
	s := newStore()
	if got := watched(t, a, s, "ABC123", ""); got["WatchlistAnnotator.Hit"] != true {
		t.Errorf("stale copy: %v", got)
	}
	s.close()
}

// Without a list there is no answer, rather than a miss.
func TestWatchlistThatCannotBeRead(t *testing.T) {
	s := newStore()
	defer s.close()
	a := WatchlistAnnotator{Path: filepath.Join(t.TempDir(), "missing.csv")}
	m := APMessage{ACARSProcessorPrefix + "TailCode": "N1"}
	added, err := a.Annotate(s, m)
	if err == nil || added["WatchlistAnnotator.Hit"] != nil {
		t.Errorf("%v %v", added, err)
	}
}

func TestWatchlistSettingsAreChecked(t *testing.T) {
	for name, a := range map[string]WatchlistAnnotator{
		"both": {Path: "a", URL: "https://example.invalid/"}, "negative": {Path: "a", RefreshHours: -1},
	} {
		if len(a.info().problems) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}
