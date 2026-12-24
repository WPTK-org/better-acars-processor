package config_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// A value that would take much memory or time to look at is refused as it is
// read, before anything walks it or expands it.
func TestLargeValuesAreRefused(t *testing.T) {
	const running = "Steps:\n  - Filter: {Builtin: {HasText: true}}\n  - Send: {Webhook: {URL: 'https://hooks.invalid/'}}\n"
	nested := func(depth int) any {
		value := any("x")
		for range depth {
			value = []any{value}
		}
		return value
	}
	zero := 0
	set := func(value any) config.Op {
		return config.Op{Op: "set", Path: []any{"Steps", 0, "Filter", "Builtin", "StationID"}, Value: value}
	}
	for name, c := range map[string]struct {
		op   config.Op
		want string
	}{
		"nested lists":      {set(nested(9000)), "a value has more than 60 levels of lists and objects"},
		"nested as YAML":    {config.Op{Op: "setStepYAML", Index: &zero, YAML: "Filter: " + strings.Repeat("[", 9000) + strings.Repeat("]", 9000)}, "a value has more than 60 levels of lists and objects"},
		"a long text":       {set(strings.Repeat("x", 64<<10+1)), "one text is at most 64 KiB"},
		"many $$":           {set(strings.Repeat("$$", 501)), "one text may hold $$ at most 1000 times"},
		"many $$ by a ref":  {set("${X}" + strings.Repeat("$$", 1001)), "one text may hold $$ at most 1000 times"},
		"many $$ in a step": {config.Op{Op: "setStepYAML", Index: &zero, YAML: "Filter: {Builtin: {StationID: '" + strings.Repeat("$$", 1001) + "'}}"}, "one text may hold $$ at most 1000 times"},
	} {
		start := time.Now()
		_, err := config.ApplyOpsConfirmed([]byte(running), nil, nil, []config.Op{c.op}, t.TempDir(), true)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %.200v, want %q", name, err, c.want)
		}
		t.Logf("%s: %v", name, time.Since(start))
	}

	// Those of many requests add up.
	const step = "  - Filter: {Builtin: {HasText: true}}\n"
	var limit *config.LimitError
	var draft []byte
	var table *config.StepTable
	for i := range 11 {
		op := config.Op{Op: "set", Path: []any{"Steps", i, "Filter", "Builtin", "StationID"}, Value: strings.Repeat("$$", 50)}
		got, err := config.ApplyOps([]byte("Steps:\n"+strings.Repeat(step, 11)), draft, table, []config.Op{op}, t.TempDir())
		if i == 10 && !errors.As(err, &limit) || i < 10 && err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		if i < 10 {
			draft, table = got.Data, got.Table
		}
	}

	// A running config that holds more can still be edited.
	many := running + "x-note: '" + strings.Repeat("$$", 2000) + "'\n"
	if _, err := config.ApplyOps([]byte(many), nil, nil, []config.Op{set("a")}, t.TempDir()); err != nil {
		t.Errorf("a config with many $$: %v", err)
	}
}

// A line is read once for all the texts on it, not once for each.
func TestEditOfAFileWithALongLine(t *testing.T) {
	text := "Steps:\n  - Filter: {Builtin: {HasText: true}}\nx-list: [" + strings.Repeat("'\u00e9 1', ", 20_000) + "'2'] # last\n"
	start := time.Now()
	got, err := config.ApplyOps([]byte(text), nil, nil, []config.Op{{Op: "set", Path: []any{"ACARSProcessorSettings", "LogLevel"}, Value: "debug"}}, t.TempDir())
	if err != nil || !strings.Contains(string(got.Data), "'2'] # last\n") {
		t.Fatalf("error %v", err)
	}
	// It is under a second, and was half a minute.
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("the edit took %v", took)
	}
}
