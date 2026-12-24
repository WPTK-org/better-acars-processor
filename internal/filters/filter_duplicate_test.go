package filters_test

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func dedupe(window int) filters.BuiltinFilter {
	step := filters.FilterStep{Builtin: filters.BuiltinFilter{DuplicateWindowSeconds: window}}
	step.InitMemory()
	return step.Builtin
}

func TestDuplicateKey(t *testing.T) {
	const text = "FUEL ON BOARD\nREQUEST GATE"
	first := testutil.Message("ABC123", "N00001", "H1", "M01A", text)
	for name, test := range map[string]struct {
		first, second core.APMessage
		duplicate     bool
	}{
		"exact repeat":       {first, first, true},
		"other line endings": {first, testutil.Message("ABC123", "N00001", "H1", "M01A", "FUEL ON BOARD\r\nREQUEST GATE\r\n"), true},
		"other aircraft":     {first, testutil.Message("ABC124", "N00001", "H1", "M01A", text), false},
		"other label":        {first, testutil.Message("ABC123", "N00001", "80", "M01A", text), false},
		"other number":       {first, testutil.Message("ABC123", "N00001", "H1", "M02A", text), false},
		"other text":         {first, testutil.Message("ABC123", "N00001", "H1", "M01A", "FUEL ON BOARD"), false},
		"ICAO before tail":   {first, testutil.Message("ABC123", "N00002", "H1", "M01A", text), true},
		"tail without ICAO":  {testutil.Message("", "N00001", "H1", "M01A", text), testutil.Message("", "N00001", "H1", "M01A", text), true},
		"other tail":         {testutil.Message("", "N00001", "H1", "M01A", text), testutil.Message("", "N00002", "H1", "M01A", text), false},
		"no aircraft":        {testutil.Message("", "", "SA", "", "MADE UP"), testutil.Message("", "", "SA", "", "MADE UP"), true},
		"number but no text": {testutil.Message("", "N00001", "Q0", "S01A", ""), testutil.Message("", "N00001", "Q0", "S01A", ""), true},
		"no text, no number": {testutil.Message("ABC123", "", "", "", ""), testutil.Message("ABC123", "", "", "", ""), false},
	} {
		f := dedupe(60)
		for i, want := range []bool{false, test.duplicate} {
			m := []core.APMessage{test.first, test.second}[i]
			got, reason, err := f.Filter(nil, m)
			if err != nil || got != want {
				t.Errorf("%s, message %d: filtered = %t (%s, %v), want %t", name, i+1, got, reason, err, want)
			}
		}
	}
}

// A block marked partial must not hide the whole message.
func TestDuplicatePartial(t *testing.T) {
	f := dedupe(60)
	whole := testutil.Message("ABC123", "", "H1", "M01A", "MADE UP")
	partial := core.MergeAPMessages(core.APMessage{core.ACARSProcessorPrefix + "Partial": true}, whole)
	testutil.CheckFilters(t, map[string]testutil.FilterCase{"partial first": {Filter: f, M: partial, Want: false}})
	testutil.CheckFilters(t, map[string]testutil.FilterCase{"then the whole message": {Filter: f, M: whole, Want: false}})
	testutil.CheckFilters(t, map[string]testutil.FilterCase{"partial again": {Filter: f, M: partial, Want: true}})
}

func TestDuplicateWindow(t *testing.T) {
	f := dedupe(60)
	now := time.Unix(1000, 0)
	f.Duplicates().Now = func() time.Time { return now }
	m := testutil.Message("ABC123", "", "H1", "", "MADE UP")
	for _, step := range []struct {
		after int
		want  bool
	}{{0, false}, {30, true}, {29, true}, {1, false}, {59, true}, {120, false}} {
		now = now.Add(time.Duration(step.after) * time.Second)
		if got, reason, err := f.Filter(nil, m); err != nil || got != step.want {
			t.Errorf("at %d: filtered = %t (%s, %v), want %t", now.Unix(), got, reason, err, step.want)
		}
	}
	now = now.Add(time.Hour)
	f.Duplicates().SeenBefore("another", time.Minute)
	if len(f.Duplicates().Seen) != 1 {
		t.Errorf("%d keys kept, want the expired ones removed", len(f.Duplicates().Seen))
	}
}

func TestDuplicateConcurrent(t *testing.T) {
	f := dedupe(60)
	var wg sync.WaitGroup
	var mu sync.Mutex
	passed := 0
	for range 50 {
		wg.Go(func() {
			filtered, _, err := f.Filter(nil, testutil.Message("ABC123", "", "H1", "", "MADE UP"))
			mu.Lock()
			defer mu.Unlock()
			if err == nil && !filtered {
				passed++
			}
		})
	}
	wg.Wait()
	if passed != 1 {
		t.Errorf("%d copies passed, want 1", passed)
	}
}

// Two steps must not share a memory, or the second would drop everything.
func TestDuplicateMemoryIsPerStep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	yaml := "ACARSProcessorSettings: {}\nSteps:\n" +
		"  - Filter: { Builtin: { DuplicateWindowSeconds: 60 } }\n" +
		"  - Filter: { Builtin: { DuplicateWindowSeconds: 60 } }\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	c := testutil.LoadTestConfig(t, path)
	m := testutil.Message("ABC123", "", "H1", "", "MADE UP")
	for i, step := range c.Steps {
		if _, filtered, err := step.Filter.Filter(nil, m); filtered || err != nil {
			t.Errorf("step %d: filtered = %t, %v", i+1, filtered, err)
		}
	}
}

func TestMaxAge(t *testing.T) {
	at := func(age time.Duration) core.APMessage {
		return core.APMessage{core.ACARSProcessorPrefix + "UnixTimestamp": time.Now().Add(-age).Unix()}
	}
	f := filters.BuiltinFilter{MaxAgeSeconds: 60}
	strict := filters.BuiltinFilter{MaxAgeSeconds: 60, FilterOnFailure: true}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"recent":               {Filter: f, M: at(10 * time.Second), Want: false},
		"old":                  {Filter: f, M: at(2 * time.Minute), Want: true},
		"no timestamp":         {Filter: f, M: core.APMessage{}, Want: false},
		"no timestamp, strict": {Filter: strict, M: core.APMessage{}, Want: true},
	})
}

// In a replay of the recording nothing says when a message was received. Its age then
// neither drops it nor keeps the exception from keeping it, whatever the options say,
// and the row says that it was not checked.
func TestMaxAgeWhenItIsNotKnown(t *testing.T) {
	core.AgeUnknown = true
	defer func() { core.AgeUnknown = false }()
	m := core.APMessage{core.ACARSProcessorPrefix + "UnixTimestamp": time.Now().Unix(), core.ACARSProcessorPrefix + "MessageText": "MADE UP"}
	age, long := filters.BuiltinFilter{MaxAgeSeconds: 60}, filters.BuiltinFilter{MinTextLength: 100}
	with := func(f filters.BuiltinFilter, change func(*filters.BuiltinFilter)) filters.BuiltinFilter {
		change(&f)
		return f
	}
	strict := func(f *filters.BuiltinFilter) { f.FilterOnFailure = true }
	for name, c := range map[string]struct {
		step                         filters.FilterStep
		filtered, unchecked, rescued bool
	}{
		"alone":                            {filters.FilterStep{Builtin: age}, false, true, false},
		"strict":                           {filters.FilterStep{Builtin: with(age, strict)}, false, true, false},
		"strict and inverted":              {filters.FilterStep{Builtin: with(age, func(f *filters.BuiltinFilter) { f.FilterOnFailure, f.Invert = true, true })}, false, true, false},
		"strict, the result inverted":      {filters.FilterStep{Builtin: with(age, func(f *filters.BuiltinFilter) { f.FilterOnFailure, f.InvertResult = true, true })}, false, true, false},
		"with one that drops it":           {filters.FilterStep{Builtin: with(age, func(f *filters.BuiltinFilter) { f.MinTextLength = 100 })}, true, false, false},
		"as the exception":                 {filters.FilterStep{Builtin: long, Unless: &age}, false, true, true},
		"an exception with one it has":     {filters.FilterStep{Builtin: long, Unless: new(with(age, func(f *filters.BuiltinFilter) { f.MinTextLength = 3 }))}, false, true, true},
		"an exception with one it has not": {filters.FilterStep{Builtin: long, Unless: new(with(age, func(f *filters.BuiltinFilter) { f.MinTextLength = 100 }))}, true, false, false},
		"an exception that is not asked":   {filters.FilterStep{Builtin: filters.BuiltinFilter{MinTextLength: 3}, Unless: &age}, false, false, false},
	} {
		var rows []core.TraceRow
		_, filtered, sure, err := c.step.RunTraced(nil, maps.Clone(m), core.Sighting{}, &rows)
		if err != nil || filtered != c.filtered || len(rows) != 1 || rows[0].Unchecked != c.unchecked || rows[0].Rescued != c.rescued {
			t.Errorf("%s: filtered %v, rows %+v, %v", name, filtered, rows, err)
		}
		// SkipRemainingFilters goes by this, as in a live run, which knows the age.
		if want := !c.filtered && !c.rescued; sure != want {
			t.Errorf("%s: sure is %v, want %v", name, sure, want)
		}
	}
}

func TestNegativeWindowsAreRejected(t *testing.T) {
	for _, option := range []string{"DuplicateWindowSeconds", "MaxAgeSeconds"} {
		c := config.Config{Steps: []config.ProcessingStep{{}, {}}}
		b := &c.Steps[1].Filter.Builtin
		if option == "MaxAgeSeconds" {
			b.MaxAgeSeconds = -1
		} else {
			b.DuplicateWindowSeconds = -1
		}
		err := config.CheckOptions(c)
		if err == nil || !strings.Contains(err.Error(), "step 2: "+option) {
			t.Errorf("%s: error = %v", option, err)
		}
	}
	if err := config.CheckOptions(config.Config{Steps: []config.ProcessingStep{{}}}); err != nil {
		t.Error(err)
	}
}

// A copy that another option of the step drops is not remembered, so the next
// copy of the message is not a repeat of it.
func TestDuplicateWindowAfterAnotherOptionDropped(t *testing.T) {
	p := core.ACARSProcessorPrefix
	base := testutil.Message("", "N999ZZ", "H1", "M01A", "MADE UP TEXT")
	copyWith := func(field string, value any) core.APMessage {
		return core.MergeAPMessages(core.APMessage{field: value}, base)
	}
	for name, c := range map[string]struct {
		filter    filters.BuiltinFilter
		bad, good core.APMessage
	}{
		"decode errors": {filters.BuiltinFilter{MaximumDecodeErrors: new(0)}, copyWith("ACARSMessage.ErrorCode", int64(1)), copyWith("ACARSMessage.ErrorCode", int64(0))},
		"station":       {filters.BuiltinFilter{StationIDs: []string{"HOME"}}, copyWith(p+"StationId", "OTHER"), copyWith(p+"StationId", "HOME")},
		"signal":        {filters.BuiltinFilter{AboveSignaldB: new(-20.0)}, copyWith(p+"SignalLeveldB", -30.0), copyWith(p+"SignalLeveldB", -10.0)},
		"not checkable": {filters.BuiltinFilter{AboveSignaldB: new(-20.0), FilterOnFailure: true}, base, copyWith(p+"SignalLeveldB", -10.0)},
	} {
		c.filter.DuplicateWindowSeconds = 60
		step := filters.FilterStep{Builtin: c.filter}
		step.InitMemory()
		for i, want := range []bool{true, false, true} {
			m := []core.APMessage{c.bad, c.good, c.good}[i]
			if by, got, err := step.Filter(nil, m); got != want || err != nil {
				t.Errorf("%s, copy %d: filtered = %t by %s (%v), want %t", name, i+1, got, by, err, want)
			}
		}
	}
}

// With Invert the window keeps repeats only, so it still has to remember the
// first copy, which it drops.
func TestDuplicateWindowInverted(t *testing.T) {
	step := filters.FilterStep{Builtin: filters.BuiltinFilter{DuplicateWindowSeconds: 60, Invert: true}}
	step.InitMemory()
	m := testutil.Message("", "N999ZZ", "H1", "M01A", "MADE UP TEXT")
	for i, want := range []bool{true, false} {
		if by, got, err := step.Filter(nil, m); got != want || err != nil {
			t.Errorf("copy %d: filtered = %t by %s (%v), want %t", i+1, got, by, err, want)
		}
	}
}

// A copy that Unless rescues goes on, so the next copy of the message is a
// repeat of it.
func TestDuplicateWindowAfterARescue(t *testing.T) {
	p := core.ACARSProcessorPrefix
	heard := func(station string, level float64) core.APMessage {
		return core.MergeAPMessages(core.APMessage{p + "StationId": station, p + "SignalLeveldB": level},
			testutil.Message("", "N999ZZ", "H1", "M01A", "MADE UP TEXT"))
	}
	step := filters.FilterStep{
		Builtin: filters.BuiltinFilter{StationIDs: []string{"HOME"}, DuplicateWindowSeconds: 60},
		Unless:  &filters.BuiltinFilter{AboveSignaldB: new(-10.0)},
	}
	step.InitMemory()
	for i, c := range []struct {
		m    core.APMessage
		want bool
	}{
		{heard("OTHER", -30), true}, // dropped, so not remembered
		{heard("OTHER", -5), false}, // rescued
		{heard("HOME", -30), true},  // a repeat of that
	} {
		if by, got, err := step.Filter(nil, c.m); got != c.want || err != nil {
			t.Errorf("copy %d: filtered = %t by %s (%v), want %t", i+1, got, by, err, c.want)
		}
	}
}
