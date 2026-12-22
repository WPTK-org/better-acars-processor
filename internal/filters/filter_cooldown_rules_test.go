package filters

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

func TestCooldownAppliesToWhatUnlessKeeps(t *testing.T) {
	yes := true
	p := core.ACARSProcessorPrefix
	f := FilterStep{
		Builtin:  BuiltinFilter{Labels: []string{"H1"}},
		Unless:   &BuiltinFilter{Labels: []string{"5Z"}},
		Cooldown: CooldownFilter{Seconds: 60, Memory: NewCooldownMemory()},
	}
	m := core.APMessage{p + "Label": "5Z", p + "TailCode": "N1"}
	for i, want := range []bool{false, true} {
		if _, got, _ := f.Filter(nil, m); got != want {
			t.Errorf("%d: dropped %t", i, got)
		}
	}
	f.Unless = &BuiltinFilter{Emergency: &yes}
	emergency := core.APMessage{p + "Label": "5Z", p + "TailCode": "N1", "Tar1090Annotator.Squawk": "7700"}
	if _, got, _ := f.Filter(nil, emergency); got {
		t.Error("an emergency was dropped")
	}
}

func TestUncheckedCooldownDoesNotSkipLaterFilters(t *testing.T) {
	f := FilterStep{Cooldown: CooldownFilter{Seconds: 60, Memory: NewCooldownMemory()}, SkipRemainingFilters: true}
	if _, filtered, sure, _ := f.Run(nil, core.APMessage{}, core.Sighting{}); filtered || sure {
		t.Errorf("filtered %t, sure %t", filtered, sure)
	}
	if _, _, sure, _ := f.Run(nil, core.APMessage{core.ACARSProcessorPrefix + "TailCode": "N1"}, core.Sighting{}); !sure {
		t.Error("a checked cooldown is not sure")
	}
}
