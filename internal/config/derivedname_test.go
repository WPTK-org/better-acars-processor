package config

import (
	"path/filepath"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
)

// The name the check works out is the one the annotator makes: the check asks it.
func TestWatchlistDerivedNameIsTheAnnotators(t *testing.T) {
	dir, _ := ownLayout(t)
	for _, a := range []annotators.WatchlistAnnotator{
		{CacheFile: "messages.db", URL: urlOne},
		{URL: urlTwo},
		{CacheFile: "sub/list", URL: urlOne},
		{CacheFile: "list.tar.gz", URL: urlOne},
	} {
		written := a.Written()
		if len(written) != 2 || written[1] != written[0]+".etag" {
			t.Fatalf("%+v writes %v", a, written)
		}
		if got := a.File(); got != filepath.Join(dir, filepath.FromSlash(written[0])) {
			t.Errorf("%+v: the program writes %s and the check sees %s", a, got, written[0])
		}
		if written[0] != derivedName(coalesce(a.CacheFile, "plane-alert-db.csv"), a.URL) {
			t.Errorf("%+v: %s", a, written[0])
		}
	}
	if got := (annotators.WatchlistAnnotator{Path: "x.csv"}).Written(); got != nil {
		t.Errorf("a path writes %v", got)
	}
	if got := (annotators.WatchlistAnnotator{CacheFile: "x.csv"}).Written(); got != nil {
		t.Errorf("no address writes %v", got)
	}
}

func coalesce(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
