package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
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
// a value read from the environment is not in them.
func TestStartWarningsHideEnvironmentValues(t *testing.T) {
	useProgramGlobals(t)
	t.Setenv("BAP_TEST_HOOK", "https://canary.example/from-the-environment")
	host := app.NewHost(app.HostOptions{ConfigDir: t.TempDir()})
	cfg := "ACARSProcessorSettings: {LogLevel: warn}\nSteps:\n  - Send:\n      Discord:\n        URL: ${BAP_TEST_HOOK}\n"
	if err := host.Start(context.Background(), []byte(cfg), t.TempDir(), "hook.yaml"); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	all := strings.Join(host.Status().Warnings, "\n")
	if strings.Contains(all, "canary") {
		t.Errorf("a warning holds the value: %q", all)
	}
	if !strings.Contains(all, "URL is not a Discord webhook address") {
		t.Errorf("the warning of the run is missing: %q", all)
	}
}
