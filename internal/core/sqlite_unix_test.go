//go:build unix

package core_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// The write-ahead log holds the newest messages. Other users of the machine could
// read it, whatever the database file allows. The folder's name is one that has to
// be escaped.
func TestTheWriteAheadLogIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "made up 100% & more?", "messages.db")
	testutil.OpenDB(t, path)
	if err := core.DB.Exec("CREATE TABLE made_up (x)").Error; err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, path + "-wal"} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("%s has mode %v, want 0600", filepath.Base(name), mode)
		}
	}
}
