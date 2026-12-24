package config_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// A setting that is unset has its default, whatever a merge or the same key in
// another case holds.
func TestUnsetBringsNothingBack(t *testing.T) {
	const base = "x-base: &base\n  Embed: true\n  URL: https://hooks.invalid/x\nx-more: &more\n  Embed: true\nSteps:\n  - Send:\n      Discord:\n"
	embed := []any{"Steps", 0, "Send", "Discord", "Embed"}
	for name, text := range map[string]string{
		"overrides a merge":     base + "        <<: *base\n        Embed: false\n",
		"only merged":           base + "        <<: *base\n",
		"overrides two merges":  base + "        <<: [*more, *base]\n        Embed: false\n",
		"twice in another case": base + "        URL: https://hooks.invalid/x\n        embed: true\n        Embed: false\n",
		"the block is merged":   "x-send: &send\n  Discord: {URL: https://hooks.invalid/x, Embed: true}\nSteps:\n  - Send:\n      <<: *send\n      Discord:\n        Embed: false\n",
	} {
		got, err := config.ApplyOps([]byte(text), nil, nil, []config.Op{{Op: "unset", Path: embed}}, t.TempDir())
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if c, _, err := load(t, string(got.Data)); len(c.Steps) != 1 || c.Steps[0].Send.Discord.Embed {
			t.Errorf("%s: error %v\n%s", name, err, got.Data)
		}
		if want := "URL: https://hooks.invalid/x"; strings.Contains(text, "<<") && !strings.Contains(string(got.Data), want) {
			t.Errorf("%s: the draft lacks %q:\n%s", name, want, got.Data)
		}
	}
}
