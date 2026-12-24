package filters_test

import (
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// The model is not asked about a message that the cooldown will drop. When the
// cooldown ends just after that look, the message must not go on unasked.
func TestCooldownThatEndsAfterTheModelWasSkipped(t *testing.T) {
	model := testutil.FakeModel(t, testutil.No)
	s := testutil.LLMEnv(t, core.LLMSettings{})
	now := time.Unix(1_700_000_000, 0)
	old := core.FilterNow
	t.Cleanup(func() { core.FilterNow = old })
	core.FilterNow = func() time.Time { return now }
	step := filters.FilterStep{LLM: testutil.LLMFilter(model.URL), Cooldown: filters.CooldownFilter{Seconds: 60}}
	step.InitMemory()
	m := testutil.ReceivedMessage()
	if filtered, _, err := step.Cooldown.Filter(nil, m); filtered || err != nil {
		t.Fatalf("the first message: %v %v", filtered, err)
	}
	now = now.Add(time.Minute - time.Microsecond)
	core.FilterNow = func() time.Time { defer func() { now = now.Add(time.Microsecond) }(); return now }
	name, filtered, _, err := step.Run(s, m, core.Sighting{})
	if err != nil {
		t.Fatal(err)
	}
	if asked := len(model.All()); asked == 0 && !filtered {
		t.Error("the message went on, and the model was not asked")
	}
	if name != "CooldownFilter(n00001)" {
		t.Errorf("dropped by %q", name)
	}
}
