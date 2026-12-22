package core_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	log "github.com/sirupsen/logrus"
)

// Colour is on only when asked for, or when unset and logging to a terminal.
func TestColorOutput(t *testing.T) {
	old := config.StderrIsTerminal
	t.Cleanup(func() { config.StderrIsTerminal = old })
	t.Setenv("NO_COLOR", "") // the machine running the tests may set it
	yes, no := true, false
	for _, c := range []struct {
		set      *bool
		terminal bool
		want     bool
	}{
		{nil, true, true},
		{nil, false, false},
		{&yes, false, true},
		{&no, true, false},
	} {
		config.StderrIsTerminal = func() bool { return c.terminal }
		testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{ColorOutput: c.set}})
		if got := strings.Contains(core.Success("x"), "\x1b"); got != c.want {
			t.Errorf("set %v, terminal %t: coloured %t, want %t", c.set, c.terminal, got, c.want)
		}
	}
}

// The words in the message log are coloured once the config asks for colour.
func TestFilterActionIsColoured(t *testing.T) {
	yes := true
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{ColorOutput: &yes}})
	for _, filtered := range []bool{true, false} {
		if got := app.FilterAction(filtered); !strings.Contains(got, "\x1b") {
			t.Errorf("filtered %t: %q is not coloured", filtered, got)
		}
	}
}

// A value that is not a string is printed, not a panic.
func TestColorSprintfTakesAnyValue(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	off := false
	core.Settings.ColorOutput = &off
	if got := core.Note(errors.New("made up")); got != "made up" {
		t.Errorf("got %q", got)
	}
	if got := core.Note(7, "x"); got != "7 x" {
		t.Errorf("got %q", got)
	}
}

// NO_COLOR turns off the colour a terminal would get, and nothing else.
func TestNoColor(t *testing.T) {
	old := config.StderrIsTerminal
	t.Cleanup(func() { config.StderrIsTerminal = old })
	config.StderrIsTerminal = func() bool { return true }
	t.Setenv("NO_COLOR", "1")
	testutil.UseConfig(t, config.Config{})
	if core.ColorOutput() {
		t.Error("coloured despite NO_COLOR")
	}
	yes := true
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{ColorOutput: &yes}})
	if !core.ColorOutput() {
		t.Error("NO_COLOR overrode ColorOutput: true")
	}
}

// JSON logs are one object per line with no colour codes, asked for or not.
func TestJSONLogFormat(t *testing.T) {
	testutil.RestoreLogLevel(t)
	formatter, out := log.StandardLogger().Formatter, log.StandardLogger().Out
	t.Cleanup(func() { log.SetFormatter(formatter); log.SetOutput(out) })
	yes := true
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{ColorOutput: &yes, LogFormat: "json"}})
	var b strings.Builder
	log.SetOutput(&b)
	core.ConfigureLogging()
	log.Info(core.Success("made up %s", core.Note("value")))
	var entry map[string]any
	if err := json.Unmarshal([]byte(b.String()), &entry); err != nil || entry["msg"] != "made up value" {
		t.Errorf("logged %q (%v)", b.String(), err)
	}
	if config.CheckSettings(core.ACARSProcessorSettings{LogFormat: "xml"}) == nil {
		t.Error("LogFormat xml was accepted")
	}
}
