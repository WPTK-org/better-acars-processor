// Package test_test holds the tests of the program and repository as a whole.
// Tests run in this folder, so they reach the files of the repository through
// testutil.Repo.
package test_test

import (
	"os"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestMain(m *testing.M) {
	testutil.Main(m, func() { _ = os.RemoveAll(programDir) })
}
