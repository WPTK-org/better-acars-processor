package app_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// The config cannot be changed when its folder cannot be written, when the file
// is a mount of its own or a link, and when the program reads standard input.
func TestReadOnlyProbe(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("Steps: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if reason := app.ConfigBlock(path); reason != "" {
		t.Fatalf("a folder that can be written is read-only: %q", reason)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".bap-probe-*")); len(left) != 0 {
		t.Errorf("the probe left %v", left)
	}

	t.Run("write probe", func(t *testing.T) {
		defer app.UseWriteProbe(func(string) error { return os.ErrPermission })()
		if reason := app.ConfigBlock(path); !strings.Contains(reason, "folder cannot be written") {
			t.Errorf("reason %q", reason)
		}
	})
	t.Run("own mount", func(t *testing.T) {
		// st_dev of the file and of its folder differ: the file is mounted alone.
		defer app.UseDeviceOf(func(p string) (uint64, bool) {
			if p == path {
				return 7, true
			}
			return 3, true
		})()
		if reason := app.ConfigBlock(path); !strings.Contains(reason, "mount of its own") {
			t.Errorf("reason %q", reason)
		}
		// The same number is one file system.
		defer app.UseDeviceOf(func(string) (uint64, bool) { return 3, true })()
		if reason := app.ConfigBlock(path); reason != "" {
			t.Errorf("reason %q", reason)
		}
	})
	t.Run("link", func(t *testing.T) {
		real := filepath.Join(t.TempDir(), "real.yaml")
		if err := os.WriteFile(real, []byte("Steps: []\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "linked.yaml")
		if err := os.Symlink(real, link); err != nil {
			t.Skipf("no links here: %v", err)
		}
		if reason := app.ConfigBlock(link); !strings.Contains(reason, "symbolic link") {
			t.Errorf("reason %q", reason)
		}
	})
	t.Run("folder without write", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("a folder mode does not keep this user out")
		}
		locked := t.TempDir()
		file := filepath.Join(locked, "config.yaml")
		if err := os.WriteFile(file, []byte("Steps: []\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		if reason := app.ConfigBlock(file); reason == "" {
			t.Error("a folder that cannot be written is not read-only")
		}
	})
	t.Run("standard input and the status", func(t *testing.T) {
		old := core.ConfigFilePath
		t.Cleanup(func() { core.ConfigFilePath = old })
		core.ConfigFilePath = path
		if got := app.NewHost(app.HostOptions{}).Status().ReadOnly; got != nil {
			t.Errorf("status %+v", got)
		}
		if got := app.NewHost(app.HostOptions{Interactive: true}).Status().ReadOnly; got == nil || got.Reason != "reading standard input" {
			t.Errorf("status %+v", got)
		}
		defer app.UseWriteProbe(func(string) error { return os.ErrPermission })()
		if got := app.NewHost(app.HostOptions{}).Status().ReadOnly; got == nil || !strings.Contains(got.Reason, "cannot be written") {
			t.Errorf("status %+v", got)
		}
	})
}

// The config folder that others can read is a warning in the status.
func TestFolderWarning(t *testing.T) {
	defer app.UseUsersCanRead(func(string) bool { return true })()
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(t.TempDir(), "config.yaml")
	warnings := app.NewHost(app.HostOptions{}).Status().Warnings
	if len(warnings) != 1 || !strings.Contains(warnings[0], "can be read by other users") {
		t.Errorf("warnings %v", warnings)
	}
}
