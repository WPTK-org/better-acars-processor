//go:build windows

package app_test

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"golang.org/x/sys/windows"
)

// -reset-password leaves the access of auth.json as it is: the service may run as
// LocalService, which nobody can open a terminal as, so an administrator resets
// the password for it.
func TestResetPasswordKeepsAccess(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	path := filepath.Join(e.dir, "auth.json")
	if out, err := exec.Command("icacls", path, "/grant", "*S-1-5-19:F").CombinedOutput(); err != nil {
		t.Skipf("icacls: %v: %s", err, out)
	}
	access := func() string {
		t.Helper()
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		return sd.String()
	}
	before := access()
	if code := app.ResetPassword(t.Output(), e.dir); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if after := access(); after != before {
		t.Errorf("the access list is %s after the reset, it was %s", after, before)
	}
}
