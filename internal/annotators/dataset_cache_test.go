package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// A damaged copy must be fetched again, not confirmed by its ETag.
func TestFetchDatasetReplacesADamagedCopy(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"1"`)
		_, _ = w.Write([]byte("good"))
	}
	path := filepath.Join(t.TempDir(), "set.csv")
	valid := func(b []byte) error {
		if string(b) != "good" {
			return os.ErrInvalid
		}
		return nil
	}
	if err := fetchDataset(f.URL, path, 100, valid); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := fetchDataset(f.URL, path, 100, valid)
	if b, _ := os.ReadFile(path); err != nil || string(b) != "good" {
		t.Errorf("%v, %q", err, b)
	}
}

// A list kept for one address is not used for another.
func TestWatchlistCacheBelongsToItsAddress(t *testing.T) {
	lists := newFakeServer(t)
	lists.respond = func(w http.ResponseWriter, r *http.Request) {
		icao := "AAAAAA"
		if r.URL.Path == "/two" {
			icao = "BBBBBB"
		}
		_, _ = w.Write([]byte("ICAO\n" + icao + "\n"))
	}
	useConfig(t, Config{})
	old := configFilePath
	t.Cleanup(func() { configFilePath = old })
	configFilePath = filepath.Join(t.TempDir(), "config.yaml")
	for _, cache := range []string{"", "list.csv"} {
		for path, icao := range map[string]string{"/one": "AAAAAA", "/two": "BBBBBB"} {
			s := newStore()
			got := watched(t, WatchlistAnnotator{URL: lists.URL + path, CacheFile: cache}, s, icao, "")
			if got["WatchlistAnnotator.Hit"] != true {
				t.Errorf("%q %s: %v", cache, path, got)
			}
			s.close()
		}
	}
}
