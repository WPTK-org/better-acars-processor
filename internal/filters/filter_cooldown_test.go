package filters

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

func TestCooldown(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	old := core.FilterNow
	core.FilterNow = func() time.Time { return now }
	t.Cleanup(func() { core.FilterNow = old })
	p := core.ACARSProcessorPrefix
	a := core.APMessage{p + "TailCode": "G-ABCD"}
	f := CooldownFilter{Seconds: 60, Memory: NewCooldownMemory()}
	drop := func(m core.APMessage) bool {
		d, _, err := f.Filter(nil, m)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	for i, step := range []struct {
		after time.Duration
		m     core.APMessage
		want  bool
	}{
		{0, a, false},
		{time.Second, core.APMessage{p + "TailCode": "gabcd"}, true},
		{0, core.APMessage{p + "TailCode": "N1"}, false},
		{0, core.APMessage{}, false}, // nothing to go by
		{0, core.APMessage{}, false},
		{0, core.APMessage{p + "TailCode": "G-ABCD", "Tar1090Annotator.Squawk": "7700"}, false},
		// A dropped message does not start the wait again.
		{59 * time.Second, a, false},
		{0, a, true},
	} {
		now = now.Add(step.after)
		if got := drop(step.m); got != step.want {
			t.Errorf("%d: dropped %t", i, got)
		}
	}
}

func TestCooldownCountsAndKeys(t *testing.T) {
	p := core.ACARSProcessorPrefix
	f := CooldownFilter{Seconds: 60, Messages: 2, By: "flight", Memory: NewCooldownMemory()}
	m := core.APMessage{p + "FlightNumber": "XY0001"}
	for i, want := range []bool{false, false, true} {
		if got, _, _ := f.Filter(nil, m); got != want {
			t.Errorf("%d: dropped %t", i, got)
		}
	}
}

// Workers share the memory of a step: no more go on than Messages says.
func TestCooldownConcurrent(t *testing.T) {
	f := CooldownFilter{Seconds: 60, Messages: 3, Memory: NewCooldownMemory()}
	var wg sync.WaitGroup
	var passed atomic.Int32
	for range 50 {
		wg.Go(func() {
			if filtered, _, err := f.Filter(nil, core.APMessage{core.ACARSProcessorPrefix + "TailCode": "N00001"}); !filtered && err == nil {
				passed.Add(1)
			}
		})
	}
	wg.Wait()
	if n := passed.Load(); n != 3 {
		t.Errorf("%d messages passed, want 3", n)
	}
}

// A message another filter of the step drops does not count.
func TestCooldownRunsAfterTheOtherFilters(t *testing.T) {
	p := core.ACARSProcessorPrefix
	f := FilterStep{Builtin: BuiltinFilter{Labels: []string{"H1"}}, Cooldown: CooldownFilter{Seconds: 60, Memory: NewCooldownMemory()}}
	if _, filtered, _ := f.Filter(nil, core.APMessage{p + "TailCode": "N1", p + "Label": "SA"}); !filtered {
		t.Fatal("SA passed")
	}
	if name, filtered, _ := f.Filter(nil, core.APMessage{p + "TailCode": "N1", p + "Label": "H1"}); filtered {
		t.Errorf("filtered by %s", name)
	}
}

func TestCooldownSettingsAreChecked(t *testing.T) {
	for name, f := range map[string]CooldownFilter{
		"negative": {Seconds: -1}, "key": {Seconds: 1, By: "airline"}, "count": {Seconds: 1, Messages: -1},
	} {
		if len(f.Info().Problems) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}
