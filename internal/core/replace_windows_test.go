//go:build windows

package core_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"golang.org/x/sys/windows"
)

// grant gives account an entry of its own in the access list of path.
func grant(t *testing.T, path string, account *windows.SID, inheritance uint32) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	list, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_READ,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       inheritance,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
			TrusteeValue: windows.TrusteeValueFromSID(account),
		},
	}}, old)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, list, nil); err != nil {
		t.Fatal(err)
	}
}

// listed is the access list of path as text: its accounts in order, and whether
// it is cut off from the folder's.
func listed(t *testing.T, path string) (accounts []string, protected bool) {
	t.Helper()
	sids, protected := aclOf(t, path)
	for _, sid := range sids {
		accounts = append(accounts, sid.String())
	}
	return accounts, protected
}

// A replaced file keeps its access list, so that a service that runs as another
// account than the one that replaces the file can still read it.
func TestReplaceFileKeepsAccessList(t *testing.T) {
	service, err := windows.CreateWellKnownSid(windows.WinLocalServiceSid)
	if err != nil {
		t.Fatal(err)
	}
	for name, prepare := range map[string]func(dir, path string){
		"a list of its own": func(_, path string) {
			if err := core.WriteAtomic(path, []byte("old\n")); err != nil {
				t.Fatal(err)
			}
			grant(t, path, service, windows.NO_INHERITANCE)
		},
		"the list of its folder": func(dir, path string) {
			grant(t, dir, service, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
			if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "auth.json")
			prepare(dir, path)
			before, protected := listed(t, path)
			if !slices.Contains(before, service.String()) {
				t.Fatalf("the service is not in the list to begin with: %v", before)
			}
			if err := core.ReplaceFile(path, []byte("new\n")); err != nil {
				t.Fatal(err)
			}
			after, stillProtected := listed(t, path)
			if !slices.Equal(after, before) || stillProtected != protected {
				t.Errorf("the list is %v (cut off: %v), it was %v (%v)", after, stillProtected, before, protected)
			}
			if data, _ := os.ReadFile(path); string(data) != "new\n" {
				t.Errorf("content %q", data)
			}
			// WriteAtomic makes a file private, whatever was there.
			if err := core.WriteAtomic(path, []byte("again\n")); err != nil {
				t.Fatal(err)
			}
			if after, protected := listed(t, path); slices.Contains(after, service.String()) || !protected {
				t.Errorf("WriteAtomic left the list %v (cut off: %v)", after, protected)
			}
		})
	}
}
