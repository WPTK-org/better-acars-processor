package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
)

// Colour is on only when asked for, or when unset and logging to a terminal.
func TestColorOutput(t *testing.T) {
	old := stderrIsTerminal
	t.Cleanup(func() { stderrIsTerminal = old })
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
		stderrIsTerminal = func() bool { return c.terminal }
		useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{ColorOutput: c.set}})
		if got := strings.Contains(Success("x"), "\x1b"); got != c.want {
			t.Errorf("set %v, terminal %t: coloured %t, want %t", c.set, c.terminal, got, c.want)
		}
	}
}

// The words in the message log are coloured once the config asks for colour.
func TestFilterActionIsColoured(t *testing.T) {
	yes := true
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{ColorOutput: &yes}})
	for _, filtered := range []bool{true, false} {
		if got := filterAction(filtered); !strings.Contains(got, "\x1b") {
			t.Errorf("filtered %t: %q is not coloured", filtered, got)
		}
	}
}

// A value that is not a string is printed, not a panic.
func TestColorSprintfTakesAnyValue(t *testing.T) {
	useConfig(t, Config{})
	off := false
	config.ACARSProcessorSettings.ColorOutput = &off
	if got := Note(errors.New("made up")); got != "made up" {
		t.Errorf("got %q", got)
	}
	if got := Note(7, "x"); got != "7 x" {
		t.Errorf("got %q", got)
	}
}

// NO_COLOR turns off the colour a terminal would get, and nothing else.
func TestNoColor(t *testing.T) {
	old := stderrIsTerminal
	t.Cleanup(func() { stderrIsTerminal = old })
	stderrIsTerminal = func() bool { return true }
	t.Setenv("NO_COLOR", "1")
	useConfig(t, Config{})
	if colorOutput() {
		t.Error("coloured despite NO_COLOR")
	}
	yes := true
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{ColorOutput: &yes}})
	if !colorOutput() {
		t.Error("NO_COLOR overrode ColorOutput: true")
	}
}

// JSON logs are one object per line with no colour codes, asked for or not.
func TestJSONLogFormat(t *testing.T) {
	restoreLogLevel(t)
	formatter, out := log.StandardLogger().Formatter, log.StandardLogger().Out
	t.Cleanup(func() { log.SetFormatter(formatter); log.SetOutput(out) })
	yes := true
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{ColorOutput: &yes, LogFormat: "json"}})
	var b strings.Builder
	log.SetOutput(&b)
	ConfigureLogging()
	log.Info(Success("made up %s", Note("value")))
	var entry map[string]any
	if err := json.Unmarshal([]byte(b.String()), &entry); err != nil || entry["msg"] != "made up value" {
		t.Errorf("logged %q (%v)", b.String(), err)
	}
	if checkSettings(ACARSProcessorSettings{LogFormat: "xml"}) == nil {
		t.Error("LogFormat xml was accepted")
	}
}
