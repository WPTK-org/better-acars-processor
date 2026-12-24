//go:build !windows

package app_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
)

// -reset-password leaves the access of auth.json as it is: the program may run as
// another account than the one that resets the password.
func TestResetPasswordKeepsAccess(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	path := filepath.Join(e.dir, "auth.json")
	if err := os.Chmod(path, 0o640); err != nil { //nolint:gosec // a mode the program does not give it, to be kept
		t.Fatal(err)
	}
	if code := app.ResetPassword(t.Output(), e.dir); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o640 {
		t.Errorf("mode %o after the reset, want 640", got)
	}
}
