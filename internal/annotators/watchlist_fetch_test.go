package annotators_test

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestFetchDataset(t *testing.T) {
	f := testutil.NewFakeServer(t)
	body, status, asked := "good 1", http.StatusOK, ""
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
		asked = r.Header.Get("If-None-Match")
		if status == http.StatusOK && asked == `"`+body+`"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"`+body+`"`)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
	path := filepath.Join(t.TempDir(), "set.csv")
	valid := func(b []byte) error {
		if string(b) == "junk" {
			return errors.New("not the dataset")
		}
		return nil
	}
	fetch := func() error { return annotators.FetchDataset(f.URL, path, 100, valid) }
	saved := func() string {
		b, _ := os.ReadFile(path)
		return string(b)
	}

	if err := fetch(); err != nil || saved() != "good 1" {
		t.Fatal(err, saved())
	}
	// Unchanged: asked with the ETag, the copy stays.
	if err := fetch(); err != nil || saved() != "good 1" || asked != `"good 1"` {
		t.Fatal(err, saved(), asked)
	}
	// What is wrong is not written over a good copy.
	for name, c := range map[string]struct {
		body   string
		status int
	}{"invalid": {"junk", 200}, "failing": {"good 2", 500}, "too large": {string(make([]byte, 200)), 200}} {
		body, status = c.body, c.status
		if err := fetch(); err == nil || saved() != "good 1" {
			t.Errorf("%s: %v, %q", name, err, saved())
		}
	}
	body, status = "good 3", http.StatusOK
	if err := fetch(); err != nil || saved() != "good 3" {
		t.Fatal(err, saved())
	}
	// Without the copy, the ETag is not sent.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := fetch(); err != nil || asked != "" || saved() != "good 3" {
		t.Fatal(err, asked, saved())
	}
}
