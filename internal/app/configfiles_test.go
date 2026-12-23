package app_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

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

// Probe files that a crash left are taken away: only regular files named as a probe
// names them, in the config folder only, and by the probe only when they are old.
func TestStaleProbeFilesAreSwept(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("Steps: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	file := func(parent, name string, age time.Time) string {
		p := filepath.Join(parent, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, age, age); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stale := file(dir, ".bap-probe-123456", old)
	fresh := file(dir, ".bap-probe-654321", time.Now())
	notAProbe := []string{file(dir, ".bap-probe-abc", old), file(dir, ".bap-probe-", old), file(dir, "bap-probe-12", old), file(dir, ".bap-probe-12.txt", old)}
	if err := os.Mkdir(filepath.Join(dir, ".bap-probe-999"), 0o700); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "recording")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	below := file(sub, ".bap-probe-5555", old)
	outside := file(t.TempDir(), "target", old)
	link := filepath.Join(dir, ".bap-probe-777")
	linked := os.Symlink(outside, link) == nil
	exists := func(p string) bool { _, err := os.Lstat(p); return err == nil }

	// A probe takes away the old file and leaves the rest.
	if reason := app.ConfigBlock(path); reason != "" {
		t.Fatalf("reason %q", reason)
	}
	if exists(stale) {
		t.Error("the old probe file is still there")
	}
	for _, p := range append(notAProbe, fresh, below, outside, filepath.Join(dir, ".bap-probe-999")) {
		if !exists(p) {
			t.Errorf("%s was removed", p)
		}
	}
	if linked && !exists(link) {
		t.Error("a link was removed")
	}
	// At start every probe file goes, whatever its age, and still nothing else.
	app.SweepProbes(dir, 0)
	if exists(fresh) {
		t.Error("a probe file is left at start")
	}
	for _, p := range append(notAProbe, below, outside) {
		if !exists(p) {
			t.Errorf("%s was removed at start", p)
		}
	}
	if linked && !exists(link) {
		t.Error("a link was removed at start")
	}
}

// A start takes away the probe files a crash left, and keeps one that was made a
// moment ago: the status may be between making it and removing it.
func TestStartKeepsAProbeBeingMade(t *testing.T) {
	useProgramGlobals(t)
	host := servedHost(t, false)
	dir := t.TempDir()
	stale := filepath.Join(dir, ".bap-probe-111")
	fresh := filepath.Join(dir, ".bap-probe-222")
	for _, p := range []string{stale, fresh} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if err := host.Start(context.Background(), []byte("Steps: []\n"), dir, "config.yaml"); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	if _, err := os.Stat(stale); err == nil {
		t.Error("the old probe file is still there")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("a probe file made a moment ago was removed")
	}
}
