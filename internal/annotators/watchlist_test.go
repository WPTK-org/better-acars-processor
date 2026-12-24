package annotators_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Made up, in the columns plane-alert-db has.
const madeWatchlist = `$ICAO,$Registration,$Operator,$Type,$ICAO Type,#CMPG,$Tag 1,$#Tag 2,$#Tag 3,Category,$#Link
ABC123,G-ABCD,Made Up Air,Made Up 1,MU1,Mil,Tag One,Tag Two,,Other Air Forces,https://example.invalid/a
def456,,Nobody,Made Up 2,MU2,Gov,,,,Made Up Category,not a link
`

func watched(t *testing.T, a annotators.WatchlistAnnotator, s *core.Store, icao, tail string) core.APMessage {
	t.Helper()
	m := core.APMessage{core.ACARSProcessorPrefix + "ICAO": icao, core.ACARSProcessorPrefix + "TailCode": tail}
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
	a, s := annotators.WatchlistAnnotator{Path: path}, core.NewStore()
	defer s.Close()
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
		"Link": "https://example.invalid/a", "Credit": annotators.WatchlistCredit,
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
	f := testutil.NewFakeServer(t)
	status, list := http.StatusOK, madeWatchlist
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(list))
	}
	a := annotators.WatchlistAnnotator{URL: f.URL, CacheFile: filepath.Join(t.TempDir(), "cache.csv"), RefreshHours: 1}
	for name, s := range map[string]*core.Store{"first": core.NewStore(), "after a restart, service down": core.NewStore()} {
		_ = name
		if got := watched(t, a, s, "ABC123", ""); got["WatchlistAnnotator.Hit"] != true {
			t.Errorf("%v", got)
		}
		s.Close()
		status = http.StatusInternalServerError
	}
	// An old copy is refreshed in the background, and close waits for it.
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(a.File(), old, old); err != nil {
		t.Fatal(err)
	}
	s := core.NewStore()
	if got := watched(t, a, s, "ABC123", ""); got["WatchlistAnnotator.Hit"] != true {
		t.Errorf("stale copy: %v", got)
	}
	s.Close()

	// With the service back, the refresh puts the new list in use.
	status = http.StatusOK
	list = strings.Replace(madeWatchlist, "Made Up Air", "Made Up Again", 1)
	if err := os.Chtimes(a.File(), old, old); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"Made Up Air", "Made Up Again"} {
		s := core.NewStore()
		if got := watched(t, a, s, "ABC123", "")["WatchlistAnnotator.Operator"]; got != want {
			t.Errorf("lookup %d after the service is back: %v, want %s", i+1, got, want)
		}
		s.Close()
	}
}

// A download that was cut off can still be a list. One that has lost many of its
// aircraft does not replace the copy in use, until the owner deletes that.
func TestWatchlistKeepsAGoodListOverAShortOne(t *testing.T) {
	rows := func(n int) string {
		var b strings.Builder
		b.WriteString("ICAO,Registration,Operator\n")
		for i := range n {
			fmt.Fprintf(&b, "%06X,,Made Up\n", 0x100000+i)
		}
		return b.String()
	}
	reply := rows(100)
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(reply)) }
	logs := testutil.CaptureLogs(t)
	a := annotators.WatchlistAnnotator{URL: f.URL, CacheFile: filepath.Join(t.TempDir(), "cache.csv"), RefreshHours: 1}
	listed := func(icao string) bool {
		s := core.NewStore()
		defer s.Close() // waits for a refresh
		return watched(t, a, s, icao, "")["WatchlistAnnotator.Hit"] == true
	}
	const last = "100063"
	// refreshed is whether the last aircraft is still listed after a refresh
	// that got a list of n.
	refreshed := func(n int) bool {
		t.Helper()
		reply = rows(n)
		old := time.Now().Add(-48 * time.Hour)
		if err := os.Chtimes(a.File(), old, old); err != nil {
			t.Fatal(err)
		}
		listed(last)
		return listed(last)
	}
	if !listed(last) {
		t.Fatal("not listed to begin with")
	}
	if !refreshed(79) {
		t.Error("a list with under four fifths of the aircraft replaced the good one")
	}
	if got := logs.String(); !strings.Contains(got, "79") || !strings.Contains(got, "delete") || !strings.Contains(got, filepath.Base(a.File())) {
		t.Errorf("the log does not say what was wrong and how to accept the list: %s", got)
	}
	if refreshed(80) {
		t.Error("a list with four fifths of the aircraft was refused")
	}
	// Deleting the copy accepts a short list.
	reply = rows(3)
	if err := os.Remove(a.File()); err != nil {
		t.Fatal(err)
	}
	if listed("100010") || !listed("100001") {
		t.Error("the short list is not in use after the copy was deleted")
	}
}

// A list given as a Path is the owner's file. It is read and never downloaded
// over, also when an address is set beside it (a config the check refuses).
func TestWatchlistPathIsNeverDownloadedOver(t *testing.T) {
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("$ICAO\nFFFFFF\n"))
	}
	path := filepath.Join(t.TempDir(), "list.csv")
	if err := os.WriteFile(path, []byte(madeWatchlist), 0o600); err != nil {
		t.Fatal(err)
	}
	// An old list is one a download would refresh, beside the messages; Close waits for it.
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	a, s := annotators.WatchlistAnnotator{Path: path, URL: f.URL, RefreshHours: 1}, core.NewStore()
	if got := watched(t, a, s, "ABC123", ""); got["WatchlistAnnotator.Hit"] != true {
		t.Errorf("the owner's list is not read: %v", got)
	}
	s.Close()
	if now, err := os.ReadFile(path); err != nil || string(now) != madeWatchlist {
		t.Errorf("the owner's list was written over: %q, %v", now, err)
	}
	select {
	case r := <-f.Requests:
		t.Errorf("the address was asked: %s %s", r.Method, r.Path)
	default:
	}
}

// Without a list there is no answer, rather than a miss.
func TestWatchlistThatCannotBeRead(t *testing.T) {
	s := core.NewStore()
	defer s.Close()
	a := annotators.WatchlistAnnotator{Path: filepath.Join(t.TempDir(), "missing.csv")}
	m := core.APMessage{core.ACARSProcessorPrefix + "TailCode": "N1"}
	added, err := a.Annotate(s, m)
	if err == nil || added["WatchlistAnnotator.Hit"] != nil {
		t.Errorf("%v %v", added, err)
	}
}

// A list that cannot be loaded is a warning once for each try, not for each
// message between two tries. The trace of every message says so.
func TestMissingWatchlistIsOneWarning(t *testing.T) {
	s := core.NewStore()
	defer s.Close()
	step := annotators.AnnotateStep{Watchlist: annotators.WatchlistAnnotator{Path: filepath.Join(t.TempDir(), "missing.csv")}}
	logs := testutil.CaptureLogs(t)
	for range 3 {
		var rows []core.TraceRow
		step.AnnotateTraced(s, core.APMessage{core.ACARSProcessorPrefix + "TailCode": "N1"}, &rows)
		if len(rows) != 1 || rows[0].Result != core.ResultFailed || !strings.Contains(rows[0].Detail, "no watchlist") {
			t.Errorf("rows %+v", rows)
		}
	}
	if n := strings.Count(logs.String(), "level=warning"); n != 1 {
		t.Errorf("%d warnings: %s", n, logs)
	}
}

func TestWatchlistSettingsAreChecked(t *testing.T) {
	for name, a := range map[string]annotators.WatchlistAnnotator{
		"both": {Path: "a", URL: "https://example.invalid/"}, "negative": {Path: "a", RefreshHours: -1},
	} {
		if len(a.Info().Problems) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}
