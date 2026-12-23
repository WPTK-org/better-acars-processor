package app_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// A start that fails always says why: when the check finds no error line of its
// own (the config was read another way than the start read it), the status holds
// one fixed line with no value.
func TestFailedStartWithoutCheckLineSaysSo(t *testing.T) {
	useProgramGlobals(t)
	defer app.UseCheckAtStart(func([]byte, string, string) ([]string, int) { return nil, 0 })()
	host := app.NewHost(app.HostOptions{ConfigDir: t.TempDir()})
	if err := host.Start(context.Background(), []byte("Stepz: []\nSteps:\n  - Filter: {Builtin: {RequireAllRegexMatches: ['(']}}\n"), t.TempDir(), "bad.yaml"); err == nil {
		t.Fatal("the bad config started")
	}
	got := host.Status().Run.Lines
	want := "error: bad.yaml could not be loaded. The program's log has the reason."
	if len(got) != 1 || got[0] != want {
		t.Errorf("lines %q, want %q", got, want)
	}
}

// The warnings of a start that works reach the status through the draft's check:
// a value read from the environment is not in them. The warning of the start
// about a setting that is not there quotes the key, which a variable can give.
func TestStartWarningsHideEnvironmentValues(t *testing.T) {
	useProgramGlobals(t)
	t.Setenv("BAP_TEST_KEY", "canary_from_the_environment")
	host := app.NewHost(app.HostOptions{ConfigDir: t.TempDir()})
	cfg := "ACARSProcessorSettings: {LogLevel: warn}\n${BAP_TEST_KEY}: 1\nSteps: []\n"
	if err := host.Start(context.Background(), []byte(cfg), t.TempDir(), "hook.yaml"); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	all := strings.Join(host.Status().Warnings, "\n")
	if strings.Contains(all, "canary") {
		t.Errorf("a warning holds the value: %q", all)
	}
	if !strings.Contains(all, "A value read from the environment or a file gave a warning") {
		t.Errorf("the line without the value is missing: %q", all)
	}
}

// What the status says of reading the config is the same at a first start and
// at a Reload: the notice that names the file's path says its name, and one that
// holds no path is kept.
func TestStatusNoticesOfReadingTheConfig(t *testing.T) {
	migration := core.OldConfigNotice("/config.yaml", core.ContainerDataDir)
	if migration == "" {
		t.Fatal("no migration notice")
	}
	const missing = "config.yaml was not found: starting with an empty config"
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	noPath := func(t *testing.T, got []string) {
		t.Helper()
		if all := strings.Join(got, "\n"); strings.Contains(all, dir) || strings.Contains(all, filepath.ToSlash(dir)) {
			t.Errorf("a line holds the path of the config folder: %q", got)
		}
	}
	// What a start or a Reload of each kind gives the status for a config that is
	// not there, and for the migration notice.
	start := func(t *testing.T, notices ...string) *app.Host {
		useProgramGlobals(t)
		host := app.NewHost(app.HostOptions{ConfigDir: dir})
		if err := host.Start(context.Background(), nil, dir, path, notices...); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(host.Stop)
		return host
	}
	restart := func(t *testing.T, notices ...string) *app.Host {
		host := start(t)
		host.Stop()
		if _, err := host.Restart(context.Background(), nil, dir, path, notices...); err != nil {
			t.Fatal(err)
		}
		return host
	}
	for name, begin := range map[string]func(*testing.T, ...string) *app.Host{"first start": start, "restart": restart} {
		t.Run("no file, "+name, func(t *testing.T) {
			_, notices, err := config.ReadFile(path, true)
			if err != nil {
				t.Fatal(err)
			}
			got := begin(t, notices...).Status().Warnings
			noPath(t, got)
			if !slices.Contains(got, missing) {
				t.Errorf("warnings %q, want %q", got, missing)
			}
		})
		t.Run("migration notice, "+name, func(t *testing.T) {
			got := begin(t, migration).Status().Warnings
			if !slices.Contains(got, migration) {
				t.Errorf("warnings %q, want the migration notice kept", got)
			}
		})
	}
	t.Run("unreadable file, first start", func(t *testing.T) {
		// A folder cannot be read as a file.
		folder := filepath.Join(dir, "folder.yaml")
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		_, notices, err := config.ReadFile(folder, true)
		if err == nil {
			t.Fatal("read a folder")
		}
		host := app.NewHost(app.HostOptions{ConfigDir: dir})
		host.Fail(folder, append(notices, migration), err)
		status := host.Status()
		noPath(t, status.Run.Lines)
		noPath(t, status.Warnings)
		if len(status.Run.Lines) != 1 || !strings.HasPrefix(status.Run.Lines[0], "error: folder.yaml cannot be read: ") {
			t.Errorf("lines %q", status.Run.Lines)
		}
		if !slices.Contains(status.Warnings, migration) {
			t.Errorf("warnings %q, want the migration notice kept", status.Warnings)
		}
	})
}
