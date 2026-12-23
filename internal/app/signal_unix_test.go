//go:build unix

package app_test

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// SIGHUP loads the file on disk again, as Reload does, and writes nothing.
func TestSighupReloads(t *testing.T) {
	useProgramGlobals(t)
	host := servedHost(t, false)
	dir := t.TempDir()
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(core.ConfigFilePath, []byte(applyConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := host.Start(context.Background(), []byte(applyConfig), dir, core.ConfigFilePath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Stop)
	edited := applyConfig + "  - Filter:\n      Builtin:\n        StationID: TEST-3\n"
	if err := os.WriteFile(core.ConfigFilePath, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the file to be loaded again", func() bool {
		job, _ := host.Status().Apply.(*app.ApplyJob)
		return job != nil && job.Kind == "reload" && job.State == "done"
	})
	if got := host.Status().Run.ID; got != 2 {
		t.Errorf("run %d, want the second", got)
	}
	if steps := host.Status().Counts.Steps; len(steps) != 2 {
		t.Errorf("steps = %v", steps)
	}
	if data, _ := os.ReadFile(core.ConfigFilePath); string(data) != edited {
		t.Error("SIGHUP wrote config.yaml")
	}
	if _, err := os.Stat(filepath.Join(dir, "config.previous.yaml")); err == nil {
		t.Error("SIGHUP wrote config.previous.yaml")
	}
}
