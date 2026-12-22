package main

import (
	"testing"
)

func TestCooldownAppliesToWhatUnlessKeeps(t *testing.T) {
	yes := true
	p := ACARSProcessorPrefix
	f := FilterStep{
		Builtin:  BuiltinFilter{Labels: []string{"H1"}},
		Unless:   &BuiltinFilter{Labels: []string{"5Z"}},
		Cooldown: CooldownFilter{Seconds: 60, memory: newCooldownMemory()},
	}
	m := APMessage{p + "Label": "5Z", p + "TailCode": "N1"}
	for i, want := range []bool{false, true} {
		if _, got, _ := f.Filter(m); got != want {
			t.Errorf("%d: dropped %t", i, got)
		}
	}
	f.Unless = &BuiltinFilter{Emergency: &yes}
	emergency := APMessage{p + "Label": "5Z", p + "TailCode": "N1", "Tar1090Annotator.Squawk": "7700"}
	if _, got, _ := f.Filter(emergency); got {
		t.Error("an emergency was dropped")
	}
}

func TestUncheckedCooldownDoesNotSkipLaterFilters(t *testing.T) {
	f := FilterStep{Cooldown: CooldownFilter{Seconds: 60, memory: newCooldownMemory()}, SkipRemainingFilters: true}
	if _, filtered, sure, _ := f.run(APMessage{}, sighting{}); filtered || sure {
		t.Errorf("filtered %t, sure %t", filtered, sure)
	}
	if _, _, sure, _ := f.run(APMessage{ACARSProcessorPrefix + "TailCode": "N1"}, sighting{}); !sure {
		t.Error("a checked cooldown is not sure")
	}
}
