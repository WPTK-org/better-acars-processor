package main

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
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
		for annotator, lookup := range map[string]func(*testing.T, *fakeServer) func(*store){
			"adsb": func(t *testing.T, f *fakeServer) func(*store) {
				pointADSBAt(t, f)
				a := ADSBExchangeAnnotator{APIKey: "made-up"}
				return func(s *store) { _, _ = a.Annotate(s, receivedMessage()) }
			},
			"tar1090": func(_ *testing.T, f *fakeServer) func(*store) {
				a := Tar1090Annotator{URL: f.URL}
				return func(s *store) { _, _ = a.Annotate(s, receivedMessage()) }
			},
		} {
			f := newFakeServer(t)
			f.respond = func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}
			run, s := lookup(t, f), newStore()
			run(s)
			run(s)
			if got := len(f.all()); got != tc.want {
				t.Errorf("%s, %s: %d requests, want %d", annotator, name, got, tc.want)
			}
		}
	}
}

func TestTTLCacheExpiresAndIsBounded(t *testing.T) {
	c, now := newTTLCache[int](), time.Now()
	c.now = func() time.Time { return now }
	c.put("a", 1, time.Minute)
	if v, ok := c.get("a"); !ok || v != 1 {
		t.Errorf("get = %v, %v", v, ok)
	}
	now = now.Add(time.Minute)
	if _, ok := c.get("a"); ok {
		t.Error("kept past its lifetime")
	}
	for i := range cacheSize + 1 {
		c.put(string(rune(i)), i, time.Minute)
	}
	if len(c.entries) > cacheSize {
		t.Errorf("%d entries, at most %d", len(c.entries), cacheSize)
	}
}

// A reply that cannot be read, such as a captive portal's page, is not kept.
func TestUnreadableRepliesAreNotCached(t *testing.T) {
	for annotator, make := range map[string]func(*testing.T, *fakeServer) Annotator{
		"adsb": func(t *testing.T, f *fakeServer) Annotator {
			pointADSBAt(t, f)
			return ADSBExchangeAnnotator{APIKey: "made-up"}
		},
		"providers": func(_ *testing.T, f *fakeServer) Annotator {
			return ADSBProvidersAnnotator{Providers: []ADSBProvider{{Name: "adsb.fi", URL: f.URL}}}
		},
		"adsbdb":  func(_ *testing.T, f *fakeServer) Annotator { return ADSBdbAnnotator{Enabled: true, URL: f.URL} },
		"tar1090": func(_ *testing.T, f *fakeServer) Annotator { return Tar1090Annotator{URL: f.URL} },
	} {
		f := answers(t, 200, "<html>Sign in to continue</html>")
		a, s := make(t, f), newStore()
		for range 2 {
			if _, err := a.Annotate(s, receivedMessage()); err == nil {
				t.Errorf("%s: no error", annotator)
			}
		}
		if got := len(f.all()); got != 2 {
			t.Errorf("%s: %d requests, want 2", annotator, got)
		}
	}
}

// A full cache drops what has expired before anything else.
func TestFullCacheDropsExpiredEntriesFirst(t *testing.T) {
	c, now := newTTLCache[int](), time.Now()
	c.now = func() time.Time { return now }
	c.put("long", 1, time.Hour)
	for i := range cacheSize - 1 {
		c.put(strconv.Itoa(i), i, time.Second)
	}
	now = now.Add(time.Minute)
	c.put("new", 2, time.Minute)
	if _, ok := c.get("long"); !ok {
		t.Error("an entry still in date was dropped")
	}
	if len(c.entries) != 2 {
		t.Errorf("%d entries, want 2", len(c.entries))
	}
}

// Positions, of which there are many, must not push out adsbdb's answers.
func TestPositionsDoNotEvictAdsbdb(t *testing.T) {
	db, positions := adsbdbServer(t), answers(t, 200, `{}`)
	s := newStore()
	ask := func(base, id string) {
		req, err := newRequest("GET", base+id, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (lookup{req: req, lifetime: time.Hour}).get(s, readsAnything); err != nil {
			t.Fatal(err)
		}
	}
	ask(db.URL, "/v0/aircraft/N00001")
	ask(positions.URL, "/first")
	cache := keep(s, replyKey{strings.TrimPrefix(positions.URL, "http://")}, newTTLCache[[]byte])
	for i := range cacheSize {
		cache.put(strconv.Itoa(i), nil, time.Hour)
	}
	ask(db.URL, "/v0/aircraft/N00001")
	if got := len(db.all()); got != 1 {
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
		"nothing":   {200, func([]byte) error { return errNothing }},
		"not found": {404, readsAnything},
	} {
		f := answers(t, tc.status, `{}`)
		s := newStore()
		for range 2 {
			req, err := newRequest("GET", f.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			l := lookup{req: req, missingLifetime: time.Hour, nothingLifetime: time.Hour}
			if _, err := l.get(s, tc.read); err != nil {
				t.Fatal(name, err)
			}
		}
		cache := keep(s, replyKey{strings.TrimPrefix(f.URL, "http://")}, newTTLCache[[]byte])
		if n := len(f.all()); n != 2 || len(cache.entries) != 0 {
			t.Errorf("%s: %d requests, %d entries kept", name, n, len(cache.entries))
		}
	}
}
