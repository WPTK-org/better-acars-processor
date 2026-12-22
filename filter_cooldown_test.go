package main

import (
	"testing"
	"time"
)

func TestCooldown(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	old := filterNow
	filterNow = func() time.Time { return now }
	t.Cleanup(func() { filterNow = old })
	p := ACARSProcessorPrefix
	a := APMessage{p + "TailCode": "G-ABCD"}
	f := CooldownFilter{Seconds: 60, memory: newCooldownMemory()}
	drop := func(m APMessage) bool {
		d, _, err := f.Filter(nil, m)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	for i, step := range []struct {
		after time.Duration
		m     APMessage
		want  bool
	}{
		{0, a, false},
		{time.Second, APMessage{p + "TailCode": "gabcd"}, true},
		{0, APMessage{p + "TailCode": "N1"}, false},
		{0, APMessage{}, false}, // nothing to go by
		{0, APMessage{}, false},
		{0, APMessage{p + "TailCode": "G-ABCD", "Tar1090Annotator.Squawk": "7700"}, false},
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
	p := ACARSProcessorPrefix
	f := CooldownFilter{Seconds: 60, Messages: 2, By: "flight", memory: newCooldownMemory()}
	m := APMessage{p + "FlightNumber": "XY0001"}
	for i, want := range []bool{false, false, true} {
		if got, _, _ := f.Filter(nil, m); got != want {
			t.Errorf("%d: dropped %t", i, got)
		}
	}
}

// A message another filter of the step drops does not count.
func TestCooldownRunsAfterTheOtherFilters(t *testing.T) {
	p := ACARSProcessorPrefix
	f := FilterStep{Builtin: BuiltinFilter{Labels: []string{"H1"}}, Cooldown: CooldownFilter{Seconds: 60, memory: newCooldownMemory()}}
	if _, filtered, _ := f.Filter(nil, APMessage{p + "TailCode": "N1", p + "Label": "SA"}); !filtered {
		t.Fatal("SA passed")
	}
	if name, filtered, _ := f.Filter(nil, APMessage{p + "TailCode": "N1", p + "Label": "H1"}); filtered {
		t.Errorf("filtered by %s", name)
	}
}

func TestCooldownSettingsAreChecked(t *testing.T) {
	for name, f := range map[string]CooldownFilter{
		"negative": {Seconds: -1}, "key": {Seconds: 1, By: "airline"}, "count": {Seconds: 1, Messages: -1},
	} {
		if len(f.info().problems) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}
