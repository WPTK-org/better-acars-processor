package config_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestOpenClawIsWarnedOfOnce(t *testing.T) {
	const step = `
  - Filter:
      LLM: {%s, UserPrompt: x}
    Annotate:
      LLM: {%s, UserPrompt: x}`
	for name, tc := range map[string]struct {
		llm  string
		want int
	}{
		"the provider":           {"Provider: openclaw, Model: openclaw/acars", 1},
		"its model, no provider": {"URL: 'http://127.0.0.1:18789/v1', Model: openclaw/acars", 1},
		"its default agent":      {"URL: 'http://127.0.0.1:18789/v1', Model: openclaw", 1},
		"a colon alias":          {"URL: 'http://127.0.0.1:18789/v1', Model: 'openclaw:acars'", 1},
		"an agent alias":         {"URL: 'http://127.0.0.1:18789/v1', Model: 'agent:acars'", 1},
		"in other case":          {"URL: 'http://127.0.0.1:18789/v1', Model: OpenClaw/acars", 1},
		"a model server":         {"URL: 'http://127.0.0.1:11434/v1', Model: qwen3:8b", 0},
		"a like-named model":     {"Model: openclaw-qwen:8b", 0},
		"another named provider": {"Provider: openrouter, Model: openclaw/x, MessageTextLeavesThisMachine: true, APIKey: made-up", 0},
	} {
		t.Run(name, func(t *testing.T) {
			one := strings.ReplaceAll(step, "%s", tc.llm)
			_, warnings := testutil.LoadWarnings(t, "Steps:"+one+one)
			got := 0
			for _, w := range warnings {
				if strings.Contains(w, "operator-level control") {
					got++
					if !strings.Contains(w, "http://127.0.0.1:11434/v1") || !strings.Contains(w, "docs/ai-openclaw.md") {
						t.Errorf("no direct route in %q", w)
					}
				}
			}
			if got != tc.want {
				t.Errorf("%d warnings, want %d: %q", got, tc.want, warnings)
			}
		})
	}
}
