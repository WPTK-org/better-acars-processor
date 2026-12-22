package core_test

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// A second message about the same aircraft must not make a second request,
// whether or not the service knew it. A failed request is not remembered.
func TestLookupsAreCached(t *testing.T) {
	for name, tc := range map[string]struct {
		body   string
		status int
		want   int
	}{
		"found":     {`{"ac":[{"r":"N00001","lat":1,"lon":2}],"aircraft":[{"r":"N00001","lat":1,"lon":2}]}`, 200, 1},
		"not found": {`{"ac":[],"aircraft":[]}`, 200, 1},
		"error":     {`{}`, 400, 2},
	} {
		for annotator, lookup := range map[string]func(*testing.T, *testutil.FakeServer) func(*core.Store){
			"adsb": func(t *testing.T, f *testutil.FakeServer) func(*core.Store) {
				testutil.PointADSBAt(t, f)
				a := annotators.ADSBExchangeAnnotator{APIKey: "made-up"}
				return func(s *core.Store) { _, _ = a.Annotate(s, testutil.ReceivedMessage()) }
			},
			"tar1090": func(_ *testing.T, f *testutil.FakeServer) func(*core.Store) {
				a := annotators.Tar1090Annotator{URL: f.URL}
				return func(s *core.Store) { _, _ = a.Annotate(s, testutil.ReceivedMessage()) }
			},
		} {
			f := testutil.NewFakeServer(t)
			f.Respond = func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}
			run, s := lookup(t, f), core.NewStore()
			run(s)
			run(s)
			if got := len(f.All()); got != tc.want {
				t.Errorf("%s, %s: %d requests, want %d", annotator, name, got, tc.want)
			}
		}
	}
}

func TestTTLCacheExpiresAndIsBounded(t *testing.T) {
	c, now := core.NewTTLCache[int](), time.Now()
	c.Now = func() time.Time { return now }
	c.Put("a", 1, time.Minute)
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Errorf("get = %v, %v", v, ok)
	}
	now = now.Add(time.Minute)
	if _, ok := c.Get("a"); ok {
		t.Error("kept past its lifetime")
	}
	for i := range core.CacheSize + 1 {
		c.Put(string(rune(i)), i, time.Minute)
	}
	if len(c.Entries) > core.CacheSize {
		t.Errorf("%d entries, at most %d", len(c.Entries), core.CacheSize)
	}
}

// A reply that cannot be read, such as a captive portal's page, is not kept.
func TestUnreadableRepliesAreNotCached(t *testing.T) {
	for annotator, make := range map[string]func(*testing.T, *testutil.FakeServer) core.Annotator{
		"adsb": func(t *testing.T, f *testutil.FakeServer) core.Annotator {
			testutil.PointADSBAt(t, f)
			return annotators.ADSBExchangeAnnotator{APIKey: "made-up"}
		},
		"providers": func(_ *testing.T, f *testutil.FakeServer) core.Annotator {
			return annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{{Name: "adsb.fi", URL: f.URL}}}
		},
		"adsbdb": func(_ *testing.T, f *testutil.FakeServer) core.Annotator {
			return annotators.ADSBdbAnnotator{Enabled: true, URL: f.URL}
		},
		"tar1090": func(_ *testing.T, f *testutil.FakeServer) core.Annotator {
			return annotators.Tar1090Annotator{URL: f.URL}
		},
	} {
		f := testutil.Answers(t, 200, "<html>Sign in to continue</html>")
		a, s := make(t, f), core.NewStore()
		for range 2 {
			if _, err := a.Annotate(s, testutil.ReceivedMessage()); err == nil {
				t.Errorf("%s: no error", annotator)
			}
		}
		if got := len(f.All()); got != 2 {
			t.Errorf("%s: %d requests, want 2", annotator, got)
		}
	}
}

// A full cache drops what has expired before anything else.
func TestFullCacheDropsExpiredEntriesFirst(t *testing.T) {
	c, now := core.NewTTLCache[int](), time.Now()
	c.Now = func() time.Time { return now }
	c.Put("long", 1, time.Hour)
	for i := range core.CacheSize - 1 {
		c.Put(strconv.Itoa(i), i, time.Second)
	}
	now = now.Add(time.Minute)
	c.Put("new", 2, time.Minute)
	if _, ok := c.Get("long"); !ok {
		t.Error("an entry still in date was dropped")
	}
	if len(c.Entries) != 2 {
		t.Errorf("%d entries, want 2", len(c.Entries))
	}
}

// Positions, of which there are many, must not push out adsbdb's answers.
func TestPositionsDoNotEvictAdsbdb(t *testing.T) {
	db, positions := testutil.ADSBdbServer(t), testutil.Answers(t, 200, `{}`)
	s := core.NewStore()
	ask := func(base, id string) {
		req, err := core.NewRequest("GET", base+id, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (core.Lookup{Req: req, Lifetime: time.Hour}).Get(s, readsAnything); err != nil {
			t.Fatal(err)
		}
	}
	ask(db.URL, "/v0/aircraft/N00001")
	ask(positions.URL, "/first")
	cache := core.Keep(s, core.ReplyKey{Host: strings.TrimPrefix(positions.URL, "http://")}, core.NewTTLCache[[]byte])
	for i := range core.CacheSize {
		cache.Put(strconv.Itoa(i), nil, time.Hour)
	}
	ask(db.URL, "/v0/aircraft/N00001")
	if got := len(db.All()); got != 1 {
		t.Errorf("%d requests to adsbdb, want 1", got)
	}
}

func readsAnything([]byte) error { return nil }

// A lifetime of 0 keeps nothing, whatever the reply holds.
func TestLookupWithNoLifetimeKeepsNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		read   func([]byte) error
	}{
		"an answer": {200, readsAnything},
		"nothing":   {200, func([]byte) error { return core.ErrNothing }},
		"not found": {404, readsAnything},
	} {
		f := testutil.Answers(t, tc.status, `{}`)
		s := core.NewStore()
		for range 2 {
			req, err := core.NewRequest("GET", f.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			l := core.Lookup{Req: req, MissingLifetime: time.Hour, NothingLifetime: time.Hour}
			if _, err := l.Get(s, tc.read); err != nil {
				t.Fatal(name, err)
			}
		}
		cache := core.Keep(s, core.ReplyKey{Host: strings.TrimPrefix(f.URL, "http://")}, core.NewTTLCache[[]byte])
		if n := len(f.All()); n != 2 || len(cache.Entries) != 0 {
			t.Errorf("%s: %d requests, %d entries kept", name, n, len(cache.Entries))
		}
	}
}
