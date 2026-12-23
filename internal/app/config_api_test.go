package app_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"sigs.k8s.io/yaml"
)

// useConfigFile makes text the config file of the program, in the folder of the
// Host, and returns its folder.
func useConfigFile(t *testing.T, e *authEnv, text string) {
	t.Helper()
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(e.dir, "config.yaml")
	if text != "" {
		if err := os.WriteFile(core.ConfigFilePath, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func getConfig(t *testing.T, e *authEnv, cookie *http.Cookie) (body string, view map[string]any) {
	t.Helper()
	w := e.do("GET", "/api/config", nil, withCookie(cookie), from(localClient))
	wantStatus(t, w, http.StatusOK)
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatalf("not JSON: %v: %s", err, w.Body)
	}
	return w.Body.String(), view
}

// canaryYAML is a config with every setting that holds text set to a value of
// its own, lists and maps with two entries, and the values of the secret ones:
// those the struct tag secret:"true" names.
func canaryYAML(t *testing.T) (data []byte, secrets []string) {
	t.Helper()
	var c config.Config
	n := 0
	var fill func(v reflect.Value, secret bool)
	fill = func(v reflect.Value, secret bool) {
		switch v.Kind() {
		case reflect.Pointer:
			v.Set(reflect.New(v.Type().Elem()))
			fill(v.Elem(), secret)
		case reflect.Struct:
			for i := range v.NumField() {
				if field := v.Type().Field(i); field.IsExported() {
					fill(v.Field(i), field.Tag.Get("secret") == "true")
				}
			}
		case reflect.Slice:
			v.Set(reflect.MakeSlice(v.Type(), 2, 2))
			for i := range 2 {
				fill(v.Index(i), secret)
			}
		case reflect.Map:
			v.Set(reflect.MakeMap(v.Type()))
			for i := range 2 {
				entry := reflect.New(v.Type().Elem()).Elem()
				fill(entry, secret)
				v.SetMapIndex(reflect.ValueOf(fmt.Sprintf("key%d", i)), entry)
			}
		case reflect.String:
			n++
			v.SetString(fmt.Sprintf("CANARY-%03d", n))
			if secret {
				secrets = append(secrets, v.String())
			}
		}
	}
	fill(reflect.ValueOf(&c).Elem(), false)
	data, err := yaml.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return data, secrets
}

func TestConfigNeedsASession(t *testing.T) {
	e, _ := signedInEnv(t)
	useConfigFile(t, e, "Steps: []\n")
	w := e.do("GET", "/api/config", nil, from(localClient))
	if !loginRefusal(t, w) {
		t.Errorf("without a session: %d %s", w.Code, w.Body)
	}
}

func TestConfigAnswer(t *testing.T) {
	e, cookie := signedInEnv(t)
	text := "Steps:\n  - Filter: {Builtin: {StationID: A1}}\n  - Send: {Webhook: {URL: \"http://example.invalid/hook\"}}\n"
	useConfigFile(t, e, text)
	_, view := getConfig(t, e, cookie)
	running := view["running"].(map[string]any)
	sum := sha256.Sum256([]byte(text))
	if running["rev"] != hex.EncodeToString(sum[:]) {
		t.Errorf("rev = %v", running["rev"])
	}
	if view["draft"] != nil {
		t.Errorf("draft = %v", view["draft"])
	}
	steps := running["steps"].([]any)
	if len(steps) != 2 || steps[0].(map[string]any)["id"] != "s1" || steps[1].(map[string]any)["id"] != "s2" {
		t.Errorf("steps = %v", steps)
	}
	yamlView := running["yaml"].(map[string]any)
	if _, document := yamlView["document"]; document || len(yamlView["steps"].([]any)) != 2 || !strings.Contains(yamlView["steps"].([]any)[0].(string), "StationID: A1") || !strings.Contains(yamlView["steps"].([]any)[1].(string), "!kept") {
		t.Errorf("yaml = %v", yamlView)
	}
	if running["effective"] == nil {
		t.Errorf("effective is null for a config that loads")
	}
	defaults := view["defaults"].(map[string]any)
	if _, ok := defaults["settings"].(map[string]any)["LogLevel"]; !ok || defaults["settings"].(map[string]any)["LogLevel"] != "info" {
		t.Errorf("defaults.settings = %v", defaults["settings"])
	}
	if _, ok := defaults["modules"].(map[string]any)["Send.Webhook"]; !ok {
		t.Errorf("defaults.modules = %v", defaults["modules"])
	}
}

func TestConfigAnswerWithoutAFile(t *testing.T) {
	e, cookie := signedInEnv(t)
	useConfigFile(t, e, "")
	_, view := getConfig(t, e, cookie)
	running := view["running"].(map[string]any)
	if len(running["steps"].([]any)) != 0 || len(running["file"].(map[string]any)) != 0 {
		t.Errorf("running = %v", running)
	}
	if running["effective"] == nil {
		t.Errorf("effective is null for a config with no file, which loads")
	}
}

// No answer holds a secret, from a config with one at every secret setting of
// every module, list items included, so one that is not hidden is found.
func TestNoSecretInTheConfigAnswer(t *testing.T) {
	e, cookie := signedInEnv(t)
	data, secrets := canaryYAML(t)
	if len(secrets) < 40 {
		t.Fatalf("only %d secrets: %v", len(secrets), secrets)
	}
	useConfigFile(t, e, string(data))
	body, _ := getConfig(t, e, cookie)
	for _, secret := range secrets {
		if strings.Contains(body, secret) {
			t.Errorf("the answer holds %s", secret)
		}
	}
	if !strings.Contains(body, `"$secret":"set"`) || !strings.Contains(body, "!kept") {
		t.Errorf("no secret was marked: %s", body)
	}
	if !strings.Contains(body, "CANARY-0") {
		t.Errorf("the settings that are not secret are hidden too")
	}
}

// The same with a config that loads, so its effective view is in the answer.
func TestNoSecretInTheEffectiveAnswer(t *testing.T) {
	e, cookie := signedInEnv(t)
	t.Setenv("BAP_TEST_CANARY", "canary-from-the-environment")
	if err := os.WriteFile(filepath.Join(e.dir, "hook"), []byte("https://discord.com/api/webhooks/1/canary-from-a-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	useConfigFile(t, e, `
ACARSProcessorSettings:
  Database: {Enabled: false}
Steps:
  - Filter:
      Builtin: {StationID: "${BAP_TEST_CANARY}"}
    Annotate:
      Tar1090: {URL: "http://tar.invalid/", PublicURL: "https://canary-name:canary-word@map.invalid/"}
    Send:
      Discord: {URL: "file:hook"}
      NewRelic: {APIKey: canary-newrelic}
      MQTT: {Broker: "mqtt://broker.invalid:1883", Username: bap, Password: canary-mqtt}
      Apprise: {URL: "http://apprise.invalid/", ConfigKey: canary-key}
      Webhook:
        URL: https://canary-webhook.invalid/path
        Headers: [{Name: X-Key, Value: canary-header-one}, {Name: X-Other, Value: canary-header-two}]
  - Send:
      Apprise: {URLs: ["discord://canary-apprise-one", "discord://canary-apprise-two"]}
`)
	body, view := getConfig(t, e, cookie)
	if view["running"].(map[string]any)["effective"] == nil {
		t.Fatalf("the config does not load: %s", body)
	}
	for _, leak := range []string{"canary-from-the-environment", "canary-from-a-file", "canary-newrelic", "canary-name", "canary-word", "canary-mqtt", "canary-apprise", "canary-key", "canary-webhook", "canary-header"} {
		if strings.Contains(body, leak) {
			t.Errorf("the answer holds %s", leak)
		}
	}
	for _, shown := range []string{"${BAP_TEST_CANARY}", "file:hook", "https://***@map.invalid/"} {
		if !strings.Contains(body, shown) {
			t.Errorf("the answer does not show %s", shown)
		}
	}
}
