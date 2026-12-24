package config_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"sigs.k8s.io/yaml"
)

// everything is every part of a view, as a page gets it.
func everything(t *testing.T, view config.FileView) string {
	t.Helper()
	var all strings.Builder
	for _, part := range []any{view.File, view.Effective, view.Steps} {
		out, err := json.Marshal(part)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(out)
		all.WriteString("\n")
	}
	return all.String()
}

// What the views hold of a config in which every setting has a canary for a value.
func TestNoSecretInAnyView(t *testing.T) {
	c := config.CanaryConfig()
	secrets := config.SecretCanaries(c)
	if len(secrets) < 40 {
		t.Fatalf("only %d secrets found: %v", len(secrets), secrets)
	}
	data, err := yaml.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	view := config.View(data, t.TempDir())
	body := everything(t, view)
	for _, secret := range secrets {
		if strings.Contains(body, secret) {
			t.Errorf("a view holds %s", secret)
		}
	}
	// The secrets are marked, and the rest is not hidden with them.
	if !strings.Contains(body, `"$secret":"set"`) || !strings.Contains(body, "!kept") {
		t.Errorf("no secret was marked: %s", body)
	}
	shown := 0
	for n := 1; n < 400; n++ {
		if name := fmt.Sprintf("CANARY-%03d", n); !slices.Contains(secrets, name) && strings.Contains(body, name) {
			shown++
		}
	}
	if shown < 40 {
		t.Errorf("only %d settings that are not secrets are shown: %s", shown, body)
	}
	// The effective view of a config that has loaded, which these values would
	// not let load.
	out, err := json.Marshal(config.EffectiveOf(*c))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if strings.Contains(string(out), secret) {
			t.Errorf("the effective view holds %s", secret)
		}
	}
	settings, modules := config.Defaults()
	if out, err := json.Marshal([]any{settings, modules}); err != nil || len(modules) == 0 || strings.Contains(string(out), "CANARY") {
		t.Errorf("defaults: %v %d %s", err, len(modules), out)
	}
}

// A key no setting has may be a secret that is misspelt, and an anchor holds
// values nothing says the type of.
func TestNoSecretInUntypedKeys(t *testing.T) {
	data := []byte(`
x-hook: &hook {URL: https://hooks.example.invalid/canary-anchor, Method: POST}
ACARSProcessorSettings:
  Pasword: canary-misspelt
Steps:
  - Send:
      Webhook: {<<: *hook}
  - Send:
      Webhook: {URL: https://hooks.example.invalid/canary-alias, Headers: [{Name: a, Value: canary-header}]}
      Discord: {URL: https://hooks.example.invalid/canary-hook}
`)
	view := config.View(data, t.TempDir())
	body := everything(t, view)
	for _, secret := range []string{"canary-anchor", "canary-misspelt", "canary-alias", "canary-header", "canary-hook"} {
		if strings.Contains(body, secret) {
			t.Errorf("a view holds %s: %s", secret, body)
		}
	}
	if len(view.Steps) != 2 {
		t.Errorf("steps = %q", view.Steps)
	}
}

// A value written as ${NAME} or file:PATH is shown as written, in every view,
// and neither the variable nor the file is read.
func TestReferencesNeverExpanded(t *testing.T) {
	t.Setenv("BAP_TEST_CANARY", "canary-from-the-environment")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "key"), []byte("http://canary-from-a-file.invalid/h\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	data := []byte(`
Steps:
  - Filter:
      Builtin: {StationID: "${BAP_TEST_CANARY}", Labels: ["${BAP_TEST_CANARY}", H1]}
    Send:
      NewRelic: {APIKey: "${BAP_TEST_CANARY}"}
      Discord: {URL: "file:key"}
      Webhook: {URL: "http://example.invalid/", Headers: [{Name: a, Value: "file:key"}]}
`)
	view := config.View(data, dir)
	if view.Effective == nil {
		t.Fatalf("the config does not load: %s", everything(t, view))
	}
	body := everything(t, view)
	for _, value := range []string{"canary-from-the-environment", "canary-from-a-file"} {
		if strings.Contains(body, value) {
			t.Errorf("a view holds %s: %s", value, body)
		}
	}
	for _, text := range []string{"${BAP_TEST_CANARY}", "file:key"} {
		if strings.Count(body, text) < 4 {
			t.Errorf("%s is not shown in the file and effective views: %s", text, body)
		}
	}
	step := view.File.(map[string]any)["Steps"].([]any)[0].(map[string]any)
	if got := step["Filter"].(map[string]any)["Builtin"].(map[string]any)["StationID"]; got != "${BAP_TEST_CANARY}" {
		t.Errorf("file StationID = %v", got)
	}
	builtin := view.Effective.(map[string]any)["Steps"].([]any)[0].(map[string]any)["Filter"].(map[string]any)["Builtin"].(map[string]any)
	if got := builtin["StationID"]; got != "${BAP_TEST_CANARY}" {
		t.Errorf("effective StationID = %v", got)
	}
	if got := builtin["Labels"].([]any); got[0] != "${BAP_TEST_CANARY}" || got[1] != "H1" {
		t.Errorf("effective Labels = %v", got)
	}
}

func TestUserinfoMasked(t *testing.T) {
	data := []byte(`
Steps:
  - Annotate:
      Tar1090: {URL: "http://tar.invalid/", PublicURL: "https://user:pw@host.invalid/map?x=1"}
  - Annotate:
      Tar1090: {URL: "http://tar.invalid/", PublicURL: "https://bob:p@ssw0rd@map.invalid/"}
`)
	view := config.View(data, t.TempDir())
	if view.Effective == nil {
		t.Fatalf("the config does not load: %s", everything(t, view))
	}
	body := everything(t, view)
	if strings.Contains(body, "user:pw") || strings.Contains(body, "pw@") || strings.Contains(body, "ssw0rd") {
		t.Errorf("a view holds the userinfo: %s", body)
	}
	if got := strings.Count(body, "https://***@host.invalid/map?x=1") + strings.Count(body, "https://***@map.invalid/"); got != 6 {
		t.Errorf("the masked addresses are shown %d times, not in the file, effective and step views: %s", got, body)
	}
}

// A setting that is set to 0 or false is not the same as one that is not set.
func TestEffectiveHasZeros(t *testing.T) {
	view := config.View([]byte(`
ACARSProcessorSettings: {MessageQueueSize: 0, LLM: {DailyTokenLimit: 0}}
Steps:
  - Filter:
      Builtin: {More: false}
  - Filter:
      Builtin: {StationID: A1}
`), t.TempDir())
	settings := view.Effective.(map[string]any)["ACARSProcessorSettings"].(map[string]any)
	if got, ok := settings["HTTPServer"].(map[string]any)["Tracks"]; !ok || got != false {
		t.Errorf("Tracks = %v, %v", got, ok)
	}
	llm := settings["LLM"].(map[string]any)
	if got, ok := llm["MaxConcurrentCalls"]; !ok || got != int64(0) {
		t.Errorf("MaxConcurrentCalls = %v, %v", got, ok)
	}
	if got, ok := llm["DailyTokenLimit"]; !ok || got != int64(0) {
		t.Errorf("DailyTokenLimit set to 0 = %v, %v", got, ok)
	}
	if got, ok := llm["DailyRequestLimit"]; !ok || got != nil {
		t.Errorf("DailyRequestLimit not set = %v, %v", got, ok)
	}
	steps := view.Effective.(map[string]any)["Steps"].([]any)
	set := steps[0].(map[string]any)["Filter"].(map[string]any)["Builtin"].(map[string]any)
	unset := steps[1].(map[string]any)["Filter"].(map[string]any)["Builtin"].(map[string]any)
	if got, ok := set["More"]; !ok || got != false {
		t.Errorf("More set to false = %v, %v", got, ok)
	}
	if got, ok := unset["More"]; !ok || got != nil {
		t.Errorf("More not set = %v, %v", got, ok)
	}
}

// A config with a wrong option still has its effective view, as far as it was
// read, and its file view is as it was written. A secret in it stays hidden.
func TestEffectiveOfConfigWithWrongOption(t *testing.T) {
	view := config.View([]byte("ACARSProcessorSettings: {LogLevel: nope}\nSteps:\n  - Send: {Discord: {URL: https://hooks.example.invalid/canary-hook}}\n  - {}\n"), t.TempDir())
	if view.Effective == nil {
		t.Errorf("no effective view")
	}
	settings := view.File.(map[string]any)["ACARSProcessorSettings"].(map[string]any)
	if settings["LogLevel"] != "nope" {
		t.Errorf("file = %v", view.File)
	}
	if len(view.Steps) != 2 || strings.Contains(everything(t, view), "canary-hook") {
		t.Errorf("steps = %q", view.Steps)
	}
	// Text that is not YAML shows nothing of itself.
	broken := config.View([]byte("Steps: [\nsecret: canary-broken"), t.TempDir())
	if strings.Contains(everything(t, broken), "canary-broken") || broken.Effective != nil {
		t.Errorf("broken: %v", everything(t, broken))
	}
}

// A config with nothing in it loads, so it has an effective view.
func TestEffectiveOfAnEmptyConfig(t *testing.T) {
	for _, text := range []string{"", "# only a comment\n", "---\n"} {
		view := config.View([]byte(text), t.TempDir())
		if view.Effective == nil {
			t.Errorf("%q: effective is null", text)
		}
	}
}

// A canary in a comment of any kind, in a step or outside, is not in a view,
// and a comment that says nothing of a secret is kept in the steps.
func TestNoSecretInComments(t *testing.T) {
	data := []byte(`# Discord: {URL: https://canary-head.invalid/h}
# - URL: https://canary-user:canary-pw@host.invalid/
ACARSProcessorSettings:
  LogLevel: info # APIKey: canary-line
  # AppPassword: "canary-quoted value"
Steps:
  # Webhook: {URL: https://canary-step-head.invalid/x, Method: POST}
  - Send: # Password: canary-step-line
      Webhook:
        URL: https://hooks.example.invalid/canary-set # keep this note
        # Tar1090: {PublicURL: https://bob:p@ssw0rd@map.invalid/}
    # - APIKey: canary-step-foot
  # token: canary-after-the-last-step
`)
	view := config.View(data, t.TempDir())
	body := everything(t, view)
	if strings.Contains(body, "canary") || strings.Contains(body, "ssw0rd") {
		t.Errorf("a view holds a canary: %s", body)
	}
	if len(view.Steps) != 1 || !strings.Contains(view.Steps[0], "keep this note") || !strings.Contains(view.Steps[0], "!kept") {
		t.Errorf("steps = %q", view.Steps)
	}
	if view.Effective == nil {
		t.Errorf("the config does not load")
	}
}

// A variable that brings in more than the file wrote (a key, an item) is not
// shown.
func TestExpandedStructureNotShown(t *testing.T) {
	t.Setenv("BAP_TEST_KEY", `StationID": "canary-station", "Labels`)
	t.Setenv("BAP_TEST_LIST", `canary-one", "canary-two`)
	view := config.View([]byte(`
Steps:
  - Filter:
      Builtin: {"${BAP_TEST_KEY}": [x]}
  - Filter:
      Builtin: {Labels: ["${BAP_TEST_LIST}", H1], StationID: plain}
`), t.TempDir())
	if view.Effective == nil {
		t.Fatalf("the config does not load: %s", everything(t, view))
	}
	if body := everything(t, view); strings.Contains(body, "canary") {
		t.Errorf("a view holds a canary: %s", body)
	}
}

// A variable can add keys through a value or a merge, not only through a key.
func TestExpandedValueAddsKeysNotShown(t *testing.T) {
	t.Setenv("BAP_TEST_V", `x", "FlightNumber": "canary`)
	t.Setenv("BAP_TEST_M", `{FlightNumber: canary}`)
	for name, data := range map[string]string{
		"value": "Steps:\n  - Filter:\n      Builtin: {TailCode: \"${BAP_TEST_V}\"}\n",
		"merge": "Steps:\n  - Filter:\n      Builtin:\n        <<: ${BAP_TEST_M}\n",
	} {
		view := config.View([]byte(data), t.TempDir())
		if view.Effective == nil {
			t.Errorf("%s: the config does not load", name)
			continue
		}
		if body := everything(t, view); strings.Contains(body, "canary") {
			t.Errorf("%s: a view holds a canary: %s", name, body)
		}
	}
}

// A secret in a comment is hidden when its value is on the lines under it.
func TestNoSecretOnNextCommentLine(t *testing.T) {
	data := []byte(`Steps:
  - Send:
      # URL: |
      #   https://discord.com/api/webhooks/1/canary-block
      # APIKey: >
      #   canary-folded
      # Webhook:
      #   URL: canary-nested
      Webhook:
        URL: https://set.invalid/y # keep this note
`)
	view := config.View(data, t.TempDir())
	if body := everything(t, view); strings.Contains(body, "canary") {
		t.Errorf("a view holds a canary: %s", body)
	}
}

// No secret setting is filled in by a default, so the views have no secret that
// the file did not write.
func TestNoSecretFromDefaults(t *testing.T) {
	settings, modules := config.Defaults()
	if out, _ := json.Marshal([]any{settings, modules}); strings.Contains(string(out), `"$secret"`) {
		t.Errorf("defaults hold a secret: %s", out)
	}
}
