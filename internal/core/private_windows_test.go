//go:build windows

package core_test

import (
	"path/filepath"
	"testing"
	"unsafe"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"golang.org/x/sys/windows"
)

// aclOf reads back the access list of path: the SIDs it grants, and whether it
// stops inheriting from the folder.
func aclOf(t *testing.T, path string) (sids []*windows.SID, protected bool) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("no access list: %v", err)
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		sids = append(sids, (*windows.SID)(unsafe.Pointer(&ace.SidStart)))
	}
	return sids, control&windows.SE_DACL_PROTECTED != 0
}

func TestPrivateDACLWindows(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	system, _ := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	admins, _ := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)

	dir := t.TempDir()
	file := filepath.Join(dir, "auth.json")
	if err := core.WriteAtomic(file, []byte("x")); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(dir, "recording")
	if err := core.MkdirPrivate(folder); err != nil {
		t.Fatal(err)
	}
	created := filepath.Join(dir, "created.db")
	if err := core.CreatePrivateFile(created); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, folder, created} {
		sids, protected := aclOf(t, path)
		if !protected {
			t.Errorf("%s inherits the access list of its folder", path)
		}
		if len(sids) == 0 {
			t.Errorf("%s has an empty access list", path)
		}
		for _, sid := range sids {
			if !windows.EqualSid(sid, user.User.Sid) && !windows.EqualSid(sid, system) && !windows.EqualSid(sid, admins) {
				t.Errorf("%s grants access to %s", path, sid)
			}
		}
	}
}
