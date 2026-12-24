package config_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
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

// What is unset in a block that is an alias goes there only: the block becomes that place's own.
func TestUnsetInAnAliasedBlock(t *testing.T) {
	const text = "x-hook: &w {URL: https://hooks.invalid/x, Method: PUT}\nSteps:\n  - Send:\n      Webhook: *w\n  - Send:\n      Webhook: *w\n"
	got, err := config.ApplyOps([]byte(text), nil, nil, []config.Op{{Op: "unset", Path: []any{"Steps", 0, "Send", "Webhook", "Method"}}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := load(t, string(got.Data))
	if err != nil {
		t.Fatal(err)
	}
	// POST is the default.
	for i, want := range []string{"POST", "PUT"} {
		if hook := c.Steps[i].Send.Webhook; hook.URL != "https://hooks.invalid/x" || hook.Method != want {
			t.Errorf("step %d: %s %s, want %s\n%s", i+1, hook.Method, hook.URL, want, got.Data)
		}
	}
}

// A setting that an edit does not name keeps its value when merges are written out,
// also one that a merge has from a merge of its own.
func TestMergesOfMergesAreWrittenOut(t *testing.T) {
	const text = `x-url: &url {URL: https://hooks.invalid/x}
x-put: &put {Method: PUT, PayloadGoTemplate: made up}
x-a: &a
  <<: *url
  Method: PATCH
x-b: &b
  <<: [*put]
  Public: true
Steps:
  - Send:
      Webhook:
        <<: %s
`
	for list, method := range map[string]string{"[*a, *b]": "PATCH", "[*b, *a]": "PUT", "*b": "PUT"} {
		given := fmt.Sprintf(text, list)
		got, err := config.ApplyOpsConfirmed([]byte(given), nil, nil, opsOf(t, `[{"op":"unset","path":["Steps",0,"Send","Webhook","Public"]}]`), t.TempDir(), true)
		if err != nil {
			t.Fatal(err)
		}
		want := settingsOfWebhook(t, given)
		want.Public = false
		if have := settingsOfWebhook(t, string(got.Data)); have.Method != method || !reflect.DeepEqual(have, want) {
			t.Errorf("%s: %+v, not %+v\n%s", list, have, want, got.Data)
		}
	}
}

func settingsOfWebhook(t *testing.T, text string) receivers.WebHookReceiver {
	t.Helper()
	c, _, _ := load(t, text) // *b alone has no URL, which is an error of the check
	if len(c.Steps) != 1 {
		t.Fatalf("no step in\n%s", text)
	}
	return c.Steps[0].Send.Webhook
}
