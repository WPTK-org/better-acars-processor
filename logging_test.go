package main

import (
	"errors"
	"strings"
	"testing"
)

// Colour is on only when asked for, or when unset and logging to a terminal.
func TestColorOutput(t *testing.T) {
	old := stderrIsTerminal
	t.Cleanup(func() { stderrIsTerminal = old })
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
