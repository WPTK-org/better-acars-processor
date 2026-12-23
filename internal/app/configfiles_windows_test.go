//go:build windows

package app

import (
	"os/exec"
	"testing"
)

func icacls(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("icacls", args...).CombinedOutput(); err != nil {
		t.Skipf("icacls %v: %v: %s", args, err, out)
	}
}

// The real look at a folder's access list, not a stand-in for it.
func TestWindowsUsersCanRead(t *testing.T) {
	dir := t.TempDir()
	// Nobody but the owner, SYSTEM and the administrators.
	icacls(t, dir, "/inheritance:r", "/grant:r", "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F")
	if windowsUsersCanRead(dir) {
		t.Error("a folder that Users cannot read is readable by users")
	}
	icacls(t, dir, "/grant", "*S-1-5-32-545:(OI)(CI)R")
	if !windowsUsersCanRead(dir) {
		t.Error("a folder that Users can read is not readable by users")
	}
	icacls(t, dir, "/remove:g", "*S-1-5-32-545")
	if windowsUsersCanRead(dir) {
		t.Error("Users was taken away and the folder is still readable by users")
	}
	icacls(t, dir, "/grant", "*S-1-1-0:(OI)(CI)R")
	if !windowsUsersCanRead(dir) {
		t.Error("a folder that everyone can read is not readable by users")
	}
	if windowsUsersCanRead(dir + `\nope`) {
		t.Error("a folder that is not there is readable")
	}
}
