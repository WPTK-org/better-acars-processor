package app_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"sigs.k8s.io/yaml"
)

// secretSetting is a setting the config tags as a secret, with every place in a
// filled config where it is held.
type secretSetting struct {
	name   string
	values []reflect.Value
}

// filledConfig is a config with every text setting set, lists and maps with two
// entries, and the secret settings it holds.
func filledConfig() (*config.Config, []*secretSetting) {
	var c config.Config
	byName := map[string]*secretSetting{}
	var order []*secretSetting
	n := 0
	var fill func(v reflect.Value, name string, secret bool)
	fill = func(v reflect.Value, name string, secret bool) {
		switch v.Kind() {
		case reflect.Pointer:
			v.Set(reflect.New(v.Type().Elem()))
			fill(v.Elem(), name, secret)
		case reflect.Struct:
			for i := range v.NumField() {
				if field := v.Type().Field(i); field.IsExported() {
					fill(v.Field(i), name+"."+field.Name, field.Tag.Get("secret") == "true")
				}
			}
		case reflect.Slice:
			// One step is enough: it holds every module, and a smaller file is faster to check.
			size := 2
			if name == ".Steps" {
				size = 1
			}
			v.Set(reflect.MakeSlice(v.Type(), size, size))
			for i := range size {
				fill(v.Index(i), name+"[]", secret)
			}
		case reflect.Map:
			v.Set(reflect.MakeMap(v.Type()))
			for i := range 2 {
				entry := reflect.New(v.Type().Elem()).Elem()
				fill(entry, name+"{}", secret)
				v.SetMapIndex(reflect.ValueOf(fmt.Sprintf("key%d", i)), entry)
			}
		case reflect.String:
			n++
			v.SetString(fmt.Sprintf("plain-%03d", n))
			if secret {
				s := byName[name]
				if s == nil {
					s = &secretSetting{name: name}
					byName[name] = s
					order = append(order, s)
				}
				// A map's entries are copies, so only a value that is set where it is kept is held.
				s.values = append(s.values, v)
			}
		}
	}
	fill(reflect.ValueOf(&c).Elem(), "", false)
	return &c, order
}

// markers are ways a value of a secret setting can be wrong, whatever a
// validator may object to: a space, a line end, no scheme, a quote, a percent.
func markers(i int) []string {
	return []string{
		fmt.Sprintf("MARKER%03dwith a space", i),
		fmt.Sprintf("MARKER%03d\nsecond-line", i),
		fmt.Sprintf("://MARKER%03d:no-scheme%%s\"quoted\"\\back@[bad", i),
	}
}

// takenOp is let through although it changes an address: the step it writes holds
// none of the secrets of the one before.
const takenOp = `[{"op":"setStepYAML","index":0,"yaml":"Send:\n  Webhook:\n    URL: https://elsewhere.invalid/\n"}]`

// failingOps are requests that end in each kind of refusal.
var failingOps = []string{
	`[{"op":"nonsense"}]`,
	`[{"op":"deleteStep","index":99}]`,
	`[{"op":"set","path":["Nope"],"value":1}]`,
	`[{"op":"set","path":["Steps",0,"Send","Webhook","URL"],"value":5}]`,
	`[{"op":"set","path":["Steps",0,"Send","Webhook","URL"],"value":"${X}"}]`,
	`[{"op":"set","path":["Steps",0,"Send","JSONLines","Path"],"value":"/etc/x"}]`,
	`[{"op":"set","path":["Steps",0,"Send","Webhook","URL"],"value":"https://elsewhere.invalid/"}]`,
	`[{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"https://elsewhere.invalid/"}]`,
	`[{"op":"set","path":["Steps",0,"Send","Mqtt","Broker"],"value":"mqtt://elsewhere.invalid/"}]`,
	`[{"op":"setStepYAML","index":0,"yaml":"Filter: ["}]`,
	`[{"op":"revertStep","id":"s99"}]`,
	`[{"op":"insertItem","path":["Steps",0,"Send","Webhook","Headers"],"index":99,"value":{}}]`,
}

// No value of a secret setting comes back to a session in a line of the check, in
// the answer to an op that is refused or taken, in the draft event or in
// GET /api/config, however wrong the value is: a message names the setting, not
// the value. The -check command line keeps its output, as the person at the
// machine owns the file.
func TestNoSecretValueInAnythingASessionIsToldEver(t *testing.T) {
	_, settings := filledConfig()
	if len(settings) < 20 {
		t.Fatalf("only %d secret settings were found", len(settings))
	}
	host := servedHost(t, false)
	dir := t.TempDir()
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(dir, "config.yaml")
	cookie := host.TestSessionAt(host.Addr())
	sent := 0
	call := func(method, path, body, ifMatch string) (int, string) {
		if sent++; sent%8 == 0 {
			cookie = host.TestSessionAt(host.Addr())
		}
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
		defer func() { _ = resp.Body.Close() }()
		var text strings.Builder
		buf := make([]byte, 4096)
		for {
			k, err := resp.Body.Read(buf)
			text.Write(buf[:k])
			if err != nil {
				break
			}
		}
		return resp.StatusCode, text.String()
	}
	for index, setting := range settings {
		// Each setting is a test of its own, so that the event stream it opens is closed.
		t.Run(setting.name, func(t *testing.T) {
			for variant, marker := range markers(index) {
				c, found := filledConfig()
				// Every secret has a harmless value, except the one that is being tried.
				var target *secretSetting
				for _, s := range found {
					if s.name == setting.name {
						target = s
					}
				}
				for _, v := range target.values {
					v.SetString(marker)
				}
				data, err := yaml.Marshal(c)
				if err != nil {
					t.Fatal(err)
				}
				where := fmt.Sprintf("%s (variant %d)", setting.name, variant)
				leaks := func(source, text string) {
					t.Helper()
					if strings.Contains(text, marker) || strings.Contains(text, strings.TrimSpace(strings.SplitN(marker, "\n", 2)[0])) || strings.Contains(text, fmt.Sprintf("MARKER%03d", index)) {
						t.Errorf("%s: %s holds the value:\n%s", where, source, text)
					}
				}
				lines, _ := app.CheckDraftBytes(data, dir, "config.draft.yaml")
				leaks("a line of the check", strings.Join(lines, "\n"))
				if variant != 0 {
					continue
				}
				// The ops that are refused say nothing of it either. What the refusals say
				// does not depend on the setting, so a fourth of them is enough.
				for _, text := range slices.Concat(failingOps, []string{takenOp}) {
					if index%4 != 0 {
						break
					}
					var list []config.Op
					if err := json.Unmarshal([]byte(text), &list); err != nil {
						t.Fatal(err)
					}
					switch _, err := config.ApplyOps(data, nil, nil, list, dir); {
					case (err == nil) != (text == takenOp):
						t.Errorf("%s: %s: error %v", where, text, err)
					case err != nil:
						leaks("the error of "+text, err.Error())
					}
				}
				// What the routes answer and publish is made the same way for every setting, so a third of them are tried.
				if index%3 != 0 {
					continue
				}
				events := openStream(t, host, cookie)
				if err := os.WriteFile(core.ConfigFilePath, data, 0o600); err != nil {
					t.Fatal(err)
				}
				host.SetRunning(data)
				rev := revText(string(data))
				code, body := call("POST", "/api/draft/ops", `{"rev":"`+rev+`","ops":[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]}`, "")
				if code != http.StatusOK {
					t.Fatalf("%s: ops answered %d: %s", where, code, body)
				}
				leaks("the answer to ops", body)
				ev, _ := next(t, events, app.EventDraft)
				leaks("the draft event", ev.data)
				_, body = call("GET", "/api/config", "", "")
				leaks("GET /api/config", body)
				_, body = call("POST", "/api/draft/check", "{}", "")
				leaks("POST /api/draft/check", body)
				for _, text := range slices.Concat(failingOps, []string{takenOp}) {
					if index%8 != 0 {
						break
					}
					_, body = call("POST", "/api/draft/ops", `{"rev":"`+revText(readFile(t, filepath.Join(dir, "config.draft.yaml")))+`","ops":`+text+`}`, "")
					leaks("the answer to "+text, body)
				}
				draft := readFile(t, filepath.Join(dir, "config.draft.yaml"))
				if code, body = call("DELETE", "/api/draft", "", revText(draft)); code != http.StatusNoContent {
					t.Fatalf("%s: delete answered %d: %s", where, code, body)
				}
				next(t, events, app.EventDraft)
			}
		})
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
