package config

import (
	"os"
	"path/filepath"
	"testing"
)

// A name that is a share or a device is refused before any call that touches the
// file system, on every system: opening a share makes Windows sign in to its server.
func TestRefusedNamesNeverReachTheFileSystem(t *testing.T) {
	old := evalSymlinks
	t.Cleanup(func() { evalSymlinks = old })
	evalSymlinks = func(p string) (string, error) {
		t.Errorf("the file system was asked about %q", p)
		return old(p)
	}
	c := Confinement{Dir: t.TempDir()}
	for _, p := range []string{
		`\\server\share\x`, `//server/share/x`, `\\?\C:\x`, `//?/C:/x`, `\\.\pipe\x`, `\??\C:\x`,
		`/\server/share`, `\/server/share`, `C:x`, `c:`, "\x00",
	} {
		if c.inside(p, c.Dir) {
			t.Errorf("%q was taken to be inside", p)
		}
	}
}

// A link inside the folder that leads nowhere yet, and then out of it, is outside:
// the file would be made where the link points.
func TestConfineDanglingLink(t *testing.T) {
	dir, elsewhere := t.TempDir(), t.TempDir()
	if err := os.Symlink(filepath.Join(elsewhere, "new.txt"), filepath.Join(dir, "dangling")); err != nil {
		t.Skipf("no links here: %v", err)
	}
	c := Confinement{Dir: dir}
	if c.inside("dangling", dir) {
		t.Error("a link that points out of the folder was taken to be inside")
	}
	if !c.inside("fresh.txt", dir) {
		t.Error("a new file in the folder was refused")
	}
}
