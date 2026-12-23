//go:build windows

package app

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func init() { usersCanRead = windowsUsersCanRead }

// windowsUsersCanRead tells whether the folder's access list lets every user of the
// machine, or everyone, read in it: the list a folder made by the user has
// inherits from its parent, which on a drive's root often includes Users.
func windowsUsersCanRead(dir string) bool {
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		// No list at all lets everyone in.
		return err == nil
	}
	var others []*windows.SID
	for _, kind := range []windows.WELL_KNOWN_SID_TYPE{windows.WinBuiltinUsersSid, windows.WinWorldSid, windows.WinAuthenticatedUserSid} {
		if sid, err := windows.CreateWellKnownSid(kind); err == nil {
			others = append(others, sid)
		}
	}
	const reads = windows.FILE_READ_DATA | windows.GENERIC_READ | windows.GENERIC_ALL | windows.FILE_GENERIC_READ
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, i, &ace) != nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)) //nolint:gosec // G103: the SID is the bytes after the ACE header, and the windows package has no accessor for it
		for _, other := range others {
			if sid.Equals(other) && uint32(ace.Mask)&reads != 0 {
				return true
			}
		}
	}
	return false
}
