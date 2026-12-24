package app_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"sigs.k8s.io/yaml"
)

// useConfigFile makes text the config file of the program, in the folder of the
// Host, and returns its folder.
func useConfigFile(t *testing.T, e *authEnv, text string) {
	t.Helper()
	old := core.ConfigFilePath
	// Cleanups run last in, first out: the Host's jobs (a preview waits on a
	// timer and reads the path) end before the path is put back.
	t.Cleanup(func() { core.ConfigFilePath = old })
	t.Cleanup(e.host.Close)
	core.ConfigFilePath = filepath.Join(e.dir, "config.yaml")
	if text != "" {
		if err := os.WriteFile(core.ConfigFilePath, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// What the Host says runs is what it was started with, not the file as it is now.
	e.host.SetRunning([]byte(text))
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
        URL: https://hooks.example.invalid/canary-webhook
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

// draftEnv drives the draft routes of a Host over a config file.
type draftEnv struct {
	t      *testing.T
	e      *authEnv
	cookie *http.Cookie
	sent   int
	// running is the text the Host runs.
	running string
}

// newDraftEnv makes a Host that runs text, with its config file in a folder of its own.
func newDraftEnv(t *testing.T, text string) *draftEnv {
	t.Helper()
	e, cookie := signedInEnv(t)
	useConfigFile(t, e, text)
	e.host.SetNextStep(1)
	return &draftEnv{t: t, e: e, cookie: cookie, running: text}
}

func (d *draftEnv) file() string { return filepath.Join(d.e.dir, "config.draft.yaml") }

// draftText is the draft file, "" when there is none.
func (d *draftEnv) draftText() string {
	data, err := os.ReadFile(d.file())
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		d.t.Fatal(err)
	}
	return string(data)
}

func (d *draftEnv) do(method, path, body string, opts ...reqOpt) *httptest.ResponseRecorder {
	d.t.Helper()
	// A session may write 20 times in a second.
	if d.sent++; d.sent%10 == 0 {
		d.cookie = d.e.host.TestSession()
	}
	return d.e.do(method, path, &body, append([]reqOpt{withCookie(d.cookie), from(localClient)}, opts...)...)
}

// rev is the revision the next op is made against.
func (d *draftEnv) rev() string {
	if text := d.draftText(); text != "" {
		return revText(text)
	}
	return revText(d.running)
}

func revText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// ops posts ops against the current revision, and returns the answer.
func (d *draftEnv) ops(ops string) *httptest.ResponseRecorder {
	d.t.Helper()
	return d.opsAt(d.rev(), ops)
}

func (d *draftEnv) opsAt(rev, ops string) *httptest.ResponseRecorder {
	d.t.Helper()
	return d.do("POST", "/api/draft/ops", `{"rev":"`+rev+`","ops":`+ops+`}`)
}

// ok posts ops that must be accepted and returns the draft of the answer.
func (d *draftEnv) ok(ops string) map[string]any {
	d.t.Helper()
	w := d.ops(ops)
	wantStatus(d.t, w, http.StatusOK)
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		d.t.Fatal(err)
	}
	draft, _ := body["draft"].(map[string]any)
	return draft
}

func jsonBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("not JSON: %s", w.Body)
	}
	return body
}

func stepStates(draft map[string]any) (out []string) {
	for _, s := range draft["steps"].([]any) {
		step := s.(map[string]any)
		running, _ := step["runningId"].(string)
		out = append(out, fmt.Sprintf("%v/%s/%v", step["id"], running, step["state"]))
	}
	return out
}

const draftConfig = `# A made-up config.
ACARSProcessorSettings:
  LogLevel: warn # kept
  Database: {Enabled: false}

Steps:
  # one
  - Filter:
      Builtin:
        StationID: TEST-1
  # two
  - Send:
      Webhook:
        URL: ${WEBHOOK}
        Headers:
          - Name: X-One
            Value: one-secret
          - Name: X-Two
            Value: two-secret
  # three
  - Send:
      Discord:
        URL: file:/run/secrets/hook
`

// Each op is answered, and what it writes to the file is what the answer shows.
func TestDraftOpsWriteTheFile(t *testing.T) {
	d := newDraftEnv(t, draftConfig)
	// touches are the words of every line the op adds or removes, and no other line
	// of the file changes: a moved step moves its lines and so changes none. Nil is for
	// the one request that is several things at once.
	type step struct {
		ops, inFile, notInFile, states string
		touches                        []string
	}
	none := []string{}
	for _, tc := range []step{
		{`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`, "LogLevel: debug # kept", "LogLevel: warn", "s1/s1/same s2/s2/same s3/s3/same", []string{"LogLevel"}},
		{`[{"op":"set","path":["ACARSProcessorSettings","Timezone"],"value":"UTC"}]`, "Timezone: UTC", "", "s1/s1/same s2/s2/same s3/s3/same", []string{"Timezone"}},
		{`[{"op":"unset","path":["ACARSProcessorSettings","LogLevel"]}]`, "Timezone: UTC", "LogLevel", "s1/s1/same s2/s2/same s3/s3/same", []string{"LogLevel"}},
		{`[{"op":"revert","path":["ACARSProcessorSettings","LogLevel"]}]`, "LogLevel: warn", "LogLevel: debug", "s1/s1/same s2/s2/same s3/s3/same", []string{"LogLevel"}},
		{`[{"op":"insertItem","path":["Steps",1,"Send","Webhook","Headers"],"index":2,"value":{"Name":"X-Three","Value":"three-secret"}}]`, "X-Three", "", "s1/s1/same s2/s2/changed s3/s3/same", []string{"X-Three", "three-secret"}},
		{`[{"op":"moveItem","path":["Steps",1,"Send","Webhook","Headers"],"from":2,"to":0}]`, "- Name: X-Three", "", "s1/s1/same s2/s2/changed s3/s3/same", none},
		{`[{"op":"deleteItem","path":["Steps",1,"Send","Webhook","Headers"],"index":1}]`, "two-secret", "one-secret", "s1/s1/same s2/s2/changed s3/s3/same", []string{"X-One", "one-secret"}},
		{`[{"op":"insertStep","index":1,"step":{"Filter":{"Builtin":{"StationID":"TEST-2"}}}}]`, "StationID: TEST-2", "", "s1/s1/same n1//added s2/s2/changed s3/s3/same", []string{"Filter", "Builtin", "StationID"}},
		{`[{"op":"moveStep","from":3,"to":0}]`, "", "", "s3/s3/moved s1/s1/same n1//added s2/s2/changed", none},
		{`[{"op":"revertStep","id":"s3"}]`, "", "", "s1/s1/same n1//added s2/s2/changed s3/s3/same", none},
		{`[{"op":"setStepYAML","index":0,"yaml":"Filter:\n  Builtin:\n    StationID: TEST-9\n"}]`, "StationID: TEST-9", "StationID: TEST-1", "s1/s1/changed n1//added s2/s2/changed s3/s3/same", []string{"StationID"}},
		{`[{"op":"revertStep","id":"s2"},{"op":"deleteStep","index":2}]`, "", "", "s1/s1/changed n1//added s3/s3/same", []string{"# two", "Send", "Webhook", "URL", "Headers", "X-", "secret"}},
		// Every change is taken back but a comment that an unset removed: that is a draft.
		{`[{"op":"revertStep","id":"n1"},{"op":"revertStep","id":"s1"},{"op":"revertStep","id":"s2"},{"op":"unset","path":["ACARSProcessorSettings","Timezone"]}]`, "LogLevel: warn", "Timezone", "s1/s1/same s2/s2/same s3/s3/same", nil},
	} {
		before := d.draftText()
		draft := d.ok(tc.ops)
		file := d.draftText()
		if tc.states == "" {
			// The draft is the running config again, so it is not kept.
			if draft != nil || file != "" {
				t.Fatalf("%s: the draft was kept: %v\n%s", tc.ops, draft, file)
			}
			continue
		}
		if draft == nil || draft["rev"] != revText(file) {
			t.Fatalf("%s: the answer's rev is not the file's: %v", tc.ops, draft)
		}
		if got := strings.Join(stepStates(draft), " "); got != tc.states {
			t.Errorf("%s: steps %s, want %s", tc.ops, got, tc.states)
		}
		if tc.inFile != "" && !strings.Contains(file, tc.inFile) {
			t.Errorf("%s: %q is not in the file:\n%s", tc.ops, tc.inFile, file)
		}
		if tc.notInFile != "" && strings.Contains(file, tc.notInFile) {
			t.Errorf("%s: %q is in the file:\n%s", tc.ops, tc.notInFile, file)
		}
		if file == before {
			t.Errorf("%s: the file did not change", tc.ops)
		}
		// What is not touched is as it was, line for line.
		if tc.touches != nil {
			base := before
			if base == "" {
				base = draftConfig
			}
			removed, added := changedLines(base, file)
			for _, line := range append(removed, added...) {
				if line != "" && !slices.ContainsFunc(tc.touches, func(word string) bool { return strings.Contains(line, word) }) {
					t.Errorf("%s: the line %q is changed, and the op does not touch it", tc.ops, line)
				}
			}
		}
		if draft["savedAt"] == nil || !strings.HasSuffix(draft["savedAt"].(string), "Z") {
			t.Errorf("savedAt %v", draft["savedAt"])
		}
	}
}

// No answer holds a secret, and the file does not hold a !kept.
func TestDraftAnswersHoldNoSecret(t *testing.T) {
	d := newDraftEnv(t, draftConfig)
	w := d.ops(`[{"op":"set","path":["Steps",1,"Send","Webhook","Headers",0,"Value"],"value":"new-secret-value"},{"op":"set","path":["Steps",1,"Send","Webhook","Headers",1,"Value"],"value":{"$secret":"set"}}]`)
	wantStatus(t, w, http.StatusOK)
	for _, secret := range []string{"one-secret", "two-secret", "new-secret-value"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("the answer holds %s", secret)
		}
	}
	file := d.draftText()
	if !strings.Contains(file, "new-secret-value") || !strings.Contains(file, "two-secret") || strings.Contains(file, "!kept") {
		t.Errorf("the file:\n%s", file)
	}
	// What GET /api/config says of the draft holds none either.
	_, view := getConfig(t, d.e, d.cookie)
	body, _ := json.Marshal(view)
	for _, secret := range []string{"one-secret", "two-secret", "new-secret-value"} {
		if strings.Contains(string(body), secret) {
			t.Errorf("GET /api/config holds %s", secret)
		}
	}
	if view["draft"] == nil || view["draft"].(map[string]any)["rev"] != revText(file) {
		t.Errorf("draft: %v", view["draft"])
	}
}

// An op with the wrong revision is refused and writes nothing; so is one that
// fails, with the draft that is there.
func TestRevConflict(t *testing.T) {
	d := newDraftEnv(t, draftConfig)
	stale := revText("not the config")
	w := d.opsAt(stale, `[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`)
	wantStatus(t, w, http.StatusConflict)
	if body := jsonBody(t, w); body["error"] != "rev" || body["draft"] != nil {
		t.Errorf("answer %v", body)
	}
	if d.draftText() != "" {
		t.Error("a draft was written")
	}
	d.ok(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`)
	was := d.draftText()
	// The running revision is the wrong one now.
	w = d.opsAt(revText(draftConfig), `[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"info"}]`)
	wantStatus(t, w, http.StatusConflict)
	if body := jsonBody(t, w); body["error"] != "rev" || body["draft"].(map[string]any)["rev"] != revText(was) {
		t.Errorf("answer %v", body)
	}
	if d.draftText() != was {
		t.Error("the draft changed")
	}
	// An op that fails writes nothing of the ones before it.
	w = d.ops(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"info"},{"op":"deleteStep","index":9}]`)
	wantStatus(t, w, http.StatusUnprocessableEntity)
	if d.draftText() != was {
		t.Error("the draft changed")
	}
	// The same through DELETE.
	wantStatus(t, d.do("DELETE", "/api/draft", "", withHeader("If-Match", stale)), http.StatusConflict)
	if d.draftText() != was {
		t.Error("the draft was deleted")
	}
}

func TestDraftErrors(t *testing.T) {
	d := newDraftEnv(t, draftConfig)
	check := func(ops string, status int, code string, fields ...string) map[string]any {
		t.Helper()
		w := d.ops(ops)
		wantStatus(t, w, status)
		body := jsonBody(t, w)
		if body["error"] != code {
			t.Fatalf("%s: %v", ops, body)
		}
		for _, f := range fields {
			if _, ok := body[f]; !ok {
				t.Errorf("%s: no %q in %v", ops, f, body)
			}
		}
		if d.draftText() != "" {
			t.Errorf("%s: a draft was written", ops)
		}
		return body
	}
	body := check(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"x"},{"op":"deleteStep","index":9}]`, 422, "op", "index", "message")
	if body["index"] != float64(1) {
		t.Errorf("index %v", body["index"])
	}
	check(`[{"op":"nonsense"}]`, 422, "op", "index", "message")
	check(`[{"op":"set","path":["Nope"],"value":1}]`, 422, "op", "index", "message")
	for _, tc := range []struct {
		ops  string
		path []any
	}{
		{`[{"op":"set","path":["Steps",2,"Send","Discord","URL"],"value":"file:../../x"}]`, []any{"Steps", float64(2), "Send", "Discord", "URL"}},
		{`[{"op":"set","path":["Steps",2,"Send","Discord","URL"],"value":"file:C:/Windows/win.ini"}]`, []any{"Steps", float64(2), "Send", "Discord", "URL"}},
		{`[{"op":"insertStep","index":0,"step":{"Send":{"JSONLines":{"Path":"/etc/x"}}}}]`, []any{"Steps", float64(0), "Send", "JSONLines", "Path"}},
	} {
		body = check(tc.ops, 422, "outside_folder", "index", "path", "message")
		if !reflect.DeepEqual(body["path"], tc.path) {
			t.Errorf("%s: path %v, want %v", tc.ops, body["path"], tc.path)
		}
		// What the person is told does not hold what the file system said.
		message := strings.ToLower(body["message"].(string))
		for _, os := range []string{"no such", "cannot find", "not found", "the system", "access is denied", "permission denied", strings.ToLower(d.e.dir)} {
			if strings.Contains(message, os) {
				t.Errorf("%s: message %q has %q", tc.ops, body["message"], os)
			}
		}
	}
	body = check(`[{"op":"setStepYAML","index":0,"yaml":"Filter: &a\n  Builtin: {StationID: A}\n"}]`, 422, "yaml", "index", "line", "message")
	if body["line"] != float64(1) {
		t.Errorf("line %v", body["line"])
	}
	check(`[{"op":"setStepYAML","index":0,"yaml":"Filter: [\n"}]`, 422, "yaml")
	var many []string
	for range 101 {
		many = append(many, `{"op":"unset","path":["ACARSProcessorSettings","LogLevel"]}`)
	}
	check("["+strings.Join(many, ",")+"]", 422, "op")
	check(`[{"op":"setStepYAML","index":0,"yaml":"# `+strings.Repeat("x", 65<<10)+`\nFilter: {}\n"}]`, 413, "too_large")
	// A body over 1 MiB is stopped at the edge.
	check(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"`+strings.Repeat("x", 1<<20)+`"}]`, 413, "too_large")
	// Unknown fields and other bodies are not JSON of the contract.
	wantStatus(t, d.do("POST", "/api/draft/ops", `{"rev":"x","ops":[],"more":1}`), http.StatusBadRequest)
	wantStatus(t, d.do("POST", "/api/draft/ops", `nonsense`), http.StatusBadRequest)
}

// A draft that becomes the running config again is deleted.
func TestDraftEqualToRunningIsDeleted(t *testing.T) {
	d := newDraftEnv(t, draftConfig)
	if draft := d.ok(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`); draft == nil || d.draftText() == "" {
		t.Fatal("no draft")
	}
	w := d.ops(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"warn"}]`)
	wantStatus(t, w, http.StatusOK)
	if body := jsonBody(t, w); body["draft"] != nil {
		t.Errorf("answer %v", body)
	}
	if d.draftText() != "" {
		t.Error("config.draft.yaml is still there")
	}
	_, view := getConfig(t, d.e, d.cookie)
	if view["draft"] != nil {
		t.Errorf("draft %v", view["draft"])
	}
}

func TestDraftDelete(t *testing.T) {
	d := newDraftEnv(t, draftConfig)
	wantStatus(t, d.do("DELETE", "/api/draft", "", withHeader("If-Match", d.rev())), http.StatusNotFound)
	d.ok(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`)
	wantStatus(t, d.do("DELETE", "/api/draft", ""), http.StatusConflict)
	wantStatus(t, d.do("DELETE", "/api/draft", "", withHeader("If-Match", d.rev())), http.StatusNoContent)
	if d.draftText() != "" {
		t.Error("the draft is still there")
	}
	// A draft that is not there is not an op's draft either: ops start from the running config.
	if draft := d.ok(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`); draft == nil {
		t.Error("no draft")
	}
}

// The check in the draft is what -check -c config.draft.yaml prints.
func TestDraftCheckMatchesCLI(t *testing.T) {
	d := newDraftEnv(t, draftConfig)
	for _, ops := range []string{
		`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`,
		`[{"op":"set","path":["Steps",0,"Filter","Builtin","RequireTerms","Terms"],"value":["(unclosed"]},{"op":"set","path":["ACARSProcessorSettings","Timezone"],"value":"Nowhere/Special"}]`,
	} {
		draft := d.ok(ops)
		check := draft["check"].(map[string]any)
		var got []string
		for _, line := range check["lines"].([]any) {
			got = append(got, line.(string))
		}
		old := core.ConfigFilePath
		core.ConfigFilePath = d.file()
		var out strings.Builder
		exit := app.CheckConfig(&out)
		core.ConfigFilePath = old
		// A session is told the draft by its name, not by where it is.
		text := strings.ReplaceAll(out.String(), d.file(), "config.draft.yaml")
		want := strings.Split(strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), "\n")
		if !reflect.DeepEqual(got, want) || check["exit"] != float64(exit) || check["ok"] != (exit == 0) {
			t.Errorf("check %v (exit %v), the CLI says %q (exit %d)", got, check["exit"], want, exit)
		}
		// The route says the same.
		w := d.do("POST", "/api/draft/check", "{}")
		wantStatus(t, w, http.StatusOK)
		if !reflect.DeepEqual(jsonBody(t, w)["check"], check) {
			t.Errorf("POST /api/draft/check: %s", w.Body)
		}
	}
	d2 := newDraftEnv(t, draftConfig)
	wantStatus(t, d2.do("POST", "/api/draft/check", "{}"), http.StatusNotFound)
}

// The Host keeps the text it started with: a file changed after that is not the running config.
func TestRunningConfigIsWhatStarted(t *testing.T) {
	d := newDraftEnv(t, draftConfig)
	if err := os.WriteFile(core.ConfigFilePath, []byte("Steps: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, view := getConfig(t, d.e, d.cookie)
	running := view["running"].(map[string]any)
	if running["rev"] != revText(draftConfig) || len(running["steps"].([]any)) != 3 {
		t.Errorf("running %v", running["rev"])
	}
	// The draft is of the running config, not of the file.
	d.ok(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`)
	if !strings.Contains(d.draftText(), "# A made-up config.") {
		t.Errorf("the draft is not of the running config:\n%s", d.draftText())
	}
	status := d.e.host.Status().Files
	if !status.ChangedOnDisk || !status.DraftExists || status.Draft != d.file() || status.Previous != filepath.Join(d.e.dir, "config.previous.yaml") {
		t.Errorf("files %+v", status)
	}
}

// After the program starts again with a draft on disk, its steps are matched to the running ones.
func TestDraftStepsAfterRestart(t *testing.T) {
	d := newDraftEnv(t, draftConfig)
	d.ok(`[{"op":"moveStep","from":2,"to":0},{"op":"deleteStep","index":2},{"op":"insertStep","index":1,"step":{"Send":{"Webhook":{"URL":"http://hook.invalid/"}}}}]`)
	was := d.draftText()
	again := d.e.reopen()
	again.host.SetRunning([]byte(draftConfig))
	w := again.do("GET", "/api/config", nil, withCookie(again.host.TestSession()), from(localClient))
	wantStatus(t, w, http.StatusOK)
	draft := jsonBody(t, w)["draft"].(map[string]any)
	// The new Webhook step cannot be told from s2, which was deleted and had the same
	// modules, so it is s2 changed: that is what matching by modules does.
	if got := strings.Join(stepStates(draft), " "); got != "s3/s3/same s2/s2/changed s1/s1/moved" {
		t.Errorf("steps %s", got)
	}
	if draft["rev"] != revText(was) || draft["deletedSteps"] == nil {
		t.Errorf("draft %v", draft)
	}
}

// The number of an added step is not given to another one while the program
// runs: a page that did not hear of the end of a draft would take that step for
// the one it knew.
func TestAddedStepNumbersAreNotUsedAgain(t *testing.T) {
	const add = `[{"op":"insertStep","index":3,"step":{"Send":{"Apprise":{"URL":"http://apprise.invalid/"}}}}]`
	d := newDraftEnv(t, draftConfig)
	added := func(draft map[string]any) string {
		t.Helper()
		steps := stepStates(draft)
		return steps[len(steps)-1]
	}
	if got := added(d.ok(add)); got != "n1//added" {
		t.Fatalf("the first added step is %s", got)
	}
	wantStatus(t, d.do("DELETE", "/api/draft", "", withHeader("If-Match", d.rev())), http.StatusNoContent)
	if got := added(d.ok(add)); got != "n2//added" {
		t.Errorf("after Discard the next one is %s", got)
	}
	if draft := d.ok(`[{"op":"revertStep","id":"n2"}]`); draft != nil {
		t.Fatalf("draft %v", draft)
	}
	if got := added(d.ok(add)); got != "n3//added" {
		t.Errorf("after a draft that became the running config again the next one is %s", got)
	}

	// The file was written again with the same text (a backup, a sync), or changed by hand somewhere else: the step is the same.
	rewrite := func(text string) map[string]any {
		t.Helper()
		if err := os.WriteFile(d.file(), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		later := time.Now().Add(time.Minute)
		if err := os.Chtimes(d.file(), later, later); err != nil {
			t.Fatal(err)
		}
		_, view := getConfig(t, d.e, d.cookie)
		return view["draft"].(map[string]any)
	}
	if got := added(rewrite(d.draftText())); got != "n3//added" {
		t.Errorf("after the same text was written again the step is %s", got)
	}
	if got := added(rewrite(strings.Replace(d.draftText(), "LogLevel: warn", "LogLevel: info", 1))); got != "n3//added" {
		t.Errorf("after a change by hand of a setting the step is %s", got)
	}
	// Another step in its place is another step.
	other := strings.Replace(d.draftText(), "Apprise:", "Mastodon:", 1)
	if other == d.draftText() {
		t.Fatal("the test changed nothing")
	}
	if got := added(rewrite(other)); got != "n4//added" {
		t.Errorf("another step written by hand in its place is %s", got)
	}
}

// Nor by the next run of the program: a page that is still open from before a
// restart would take that step for the one it knew.
func TestAddedStepNumbersAreNotUsedByTheNextRun(t *testing.T) {
	d := newDraftEnv(t, draftConfig)
	d.ok(`[{"op":"insertStep","index":3,"step":{"Send":{"Apprise":{"URL":"http://apprise.invalid/"}}}}]`)
	again := d.e.reopen()
	again.host.SetRunning([]byte(draftConfig))
	_, view := getConfig(t, again, again.host.TestSession())
	steps := stepStates(view["draft"].(map[string]any))
	if got := steps[len(steps)-1]; !regexp.MustCompile(`^n[0-9]{8,9}//added$`).MatchString(got) {
		t.Errorf("after a restart the added step is %s", got)
	}
	start := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	if first, next := app.FirstAdded(start), app.FirstAdded(start.Add(time.Minute)); next <= first {
		t.Errorf("a later start gives %d after %d", next, first)
	}
	// A clock that is not set yet, and the last year the pages can read the id of.
	if early, late := app.FirstAdded(time.Unix(0, 0)), app.FirstAdded(start.AddDate(30, 0, 0)); early != 1 || late > 999_999_999 {
		t.Errorf("the first number is %d in 1970 and %d in 2056", early, late)
	}
}

// A draft is told to the pages as an event, and so is its end.
func TestDraftEvent(t *testing.T) {
	host := servedHost(t, false)
	dir := t.TempDir()
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(dir, "config.yaml")
	host.SetRunning([]byte(draftConfig))
	cookie := host.TestSessionAt(host.Addr())
	events := openStream(t, host, cookie)
	post := func(method, path, body, ifMatch string) int {
		req, err := http.NewRequest(method, "http://"+host.Addr()+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		if ifMatch != "" {
			req.Header.Set("If-Match", ifMatch)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if code := post("POST", "/api/draft/ops", `{"rev":"`+revText(draftConfig)+`","ops":[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]}`, ""); code != 200 {
		t.Fatalf("ops: %d", code)
	}
	ev, _ := next(t, events, app.EventDraft)
	var got struct{ Draft map[string]any }
	if err := json.Unmarshal([]byte(ev.data), &got); err != nil || got.Draft == nil || got.Draft["check"] == nil {
		t.Errorf("draft event %v: %s", err, ev.data)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "config.draft.yaml"))
	if code := post("DELETE", "/api/draft", "", revText(string(data))); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	ev, _ = next(t, events, app.EventDraft)
	if ev.data != `{"draft":null}` {
		t.Errorf("draft event %s", ev.data)
	}
}

// The draft routes need a session.
func TestDraftNeedsASession(t *testing.T) {
	e, _ := signedInEnv(t)
	useConfigFile(t, e, draftConfig)
	for _, route := range [][2]string{{"POST", "/api/draft/ops"}, {"DELETE", "/api/draft"}, {"POST", "/api/draft/check"}} {
		if w := e.do(route[0], route[1], nil, from(localClient)); !loginRefusal(t, w) {
			t.Errorf("%v: %d %s", route, w.Code, w.Body)
		}
	}
}

// A config folder that cannot be written answers readonly to every write.
func TestDraftReadOnly(t *testing.T) {
	defer app.UseWriteProbe(func(string) error { return os.ErrPermission })()
	d := newDraftEnv(t, draftConfig)
	for _, w := range []*httptest.ResponseRecorder{
		d.ops(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`),
		d.do("DELETE", "/api/draft", "", withHeader("If-Match", "x")),
	} {
		wantStatus(t, w, http.StatusConflict)
		if body := jsonBody(t, w); body["error"] != "readonly" || body["reason"] == nil || strings.Contains(w.Body.String(), d.e.dir) {
			t.Errorf("answer %v", body)
		}
	}
	if d.draftText() != "" {
		t.Error("a draft was written")
	}
}

// Why the draft could not be changed although its folder can be written is told
// without naming the folder, and is in the log.
func TestDraftWriteFailureSaysWhy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		windows bool
		want    string
	}{
		{"a full disk", syscall.ENOSPC, false, "the draft cannot be removed: " + syscall.ENOSPC.Error()},
		{"an open file on Windows", os.ErrPermission, true, "the draft cannot be removed: another program may have it open: close it there and try again"},
		{"no right to it elsewhere", os.ErrPermission, false, "the draft cannot be removed: the folder cannot be written by this program"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(app.SetWindows(tc.windows))
			d := newDraftEnv(t, draftConfig)
			d.ok(setDebug)
			rev := revText(d.draftText())
			logs := testutil.CaptureLogs(t)
			t.Cleanup(app.SetRemoveFile(func(path string) error {
				return &os.LinkError{Op: "rename", Old: path + ".tmp", New: path, Err: tc.err}
			}))
			w := d.do("DELETE", "/api/draft", "", withHeader("If-Match", rev))
			wantStatus(t, w, http.StatusConflict)
			if body := jsonBody(t, w); body["error"] != "readonly" || body["reason"] != tc.want {
				t.Errorf("answer %v", body)
			}
			if got := logs.String(); !strings.Contains(got, tc.err.Error()) {
				t.Errorf("the log has %q", got)
			}
		})
	}
}

// A stored address says where it points and nothing else of it: the made-up user, password, path, query and fragment of
// the running config's address, and of the draft's, are in no answer, and the host is.
func TestStoredAddressShowsOnlyItsHostInTheAnswers(t *testing.T) {
	parts := []string{"canary-user", "canary-pass", "canary-path", "canary-query", "canary-fragment"}
	d := newDraftEnv(t, "Steps:\n  - Send:\n      Webhook:\n        URL: 'https://canary-user:canary-pass@hooks.example.test/canary-path?k=canary-query#canary-fragment'\n")
	changed := "http://canary-user:canary-pass@drafts.example.test:8443/canary-path?k=canary-query#canary-fragment"
	w := d.ops(`[{"op":"set","path":["Steps",0,"Send","Webhook","URL"],"value":"` + changed + `"}]`)
	wantStatus(t, w, http.StatusOK)
	config, _ := getConfig(t, d.e, d.cookie)
	for name, body := range map[string]string{"POST /api/draft/ops": w.Body.String(), "GET /api/config": config} {
		for _, part := range parts {
			if strings.Contains(body, part) {
				t.Errorf("%s holds %s", name, part)
			}
		}
	}
	if !strings.Contains(config, `"host":"https://hooks.example.test"`) || !strings.Contains(config, `"host":"http://drafts.example.test:8443"`) {
		t.Errorf("the hosts are not in the config answer: %s", config)
	}
}
