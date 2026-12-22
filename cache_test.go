package main

import (
	"net/http"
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
		"error":     {`{}`, 500, 2},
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
