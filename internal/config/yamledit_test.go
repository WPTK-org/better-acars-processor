package config_test

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"gopkg.in/yaml.v3"
)

// updating is the -update flag that testutil defines.
func updating() bool {
	f := flag.Lookup("update")
	return f != nil && f.Value.String() == "true"
}

// ops reads a list of ops as the API does.
func ops(t *testing.T, text string) []config.Op {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var list []config.Op
	if err := dec.Decode(&list); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return list
}

// edit applies ops to the draft, or to running when there is none.
func edit(t *testing.T, running, draft string, table *config.StepTable, text string) *config.Edit {
	t.Helper()
	var d []byte
	if draft != "" {
		d = []byte(draft)
	}
	got, err := config.ApplyOps([]byte(running), d, table, ops(t, text), t.TempDir())
	if err != nil {
		t.Fatalf("%v\nops: %s", err, text)
	}
	return got
}

func editErr(t *testing.T, running, text string) error {
	t.Helper()
	_, err := config.ApplyOps([]byte(running), nil, nil, ops(t, text), t.TempDir())
	if err == nil {
		t.Fatalf("no error for %s", text)
	}
	return err
}

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/edit/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

// A commented config that is edited with every kind of op keeps each comment
// that was not on a node that was removed.
func TestOpsKeepComments(t *testing.T) {
	running := readTestdata(t, "commented.yaml")
	got := edit(t, running, "", nil, `[
	  {"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"},
	  {"op":"unset","path":["ACARSProcessorSettings","Timezone"]},
	  {"op":"insertStep","index":1,"step":{"Filter":{"Builtin":{"StationID":"TEST-2"}}}},
	  {"op":"moveStep","from":3,"to":2},
	  {"op":"deleteStep","index":4},
	  {"op":"insertItem","path":["Steps",3,"Send","Webhook","Headers"],"index":0,"value":{"Name":"X-Zero","Value":"zero-secret-value"}},
	  {"op":"deleteItem","path":["Steps",3,"Send","Webhook","Headers"],"index":2}
	]`)
	if updating() {
		if err := os.WriteFile("testdata/edit/commented.golden.yaml", got.Data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := readTestdata(t, "commented.golden.yaml")
	if string(got.Data) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got.Data, want)
	}
	// Each comment of the original is in the result on the node it was on, but those
	// on what was removed. A comment is on the line it ends, or on the next line
	// that is not a comment.
	removed := []string{"# Step four: write lines.", "# kept beside the config", "# second header"}
	was, now := commentNodes(running), commentNodes(string(got.Data))
	for comment, node := range was {
		switch at, there := now[comment]; {
		case contains(removed, comment):
			if there {
				t.Errorf("the comment %q is still there, on %q", comment, at)
			}
		case !there:
			t.Errorf("the comment %q is gone", comment)
		case at != node:
			t.Errorf("the comment %q was on %q and is on %q", comment, node, at)
		}
	}
}

// commentNodes tells, for each comment of a text, the key of the node it is on.
func commentNodes(text string) map[string]string {
	lines := strings.Split(text, "\n")
	out := map[string]string{}
	for i, line := range lines {
		hash := strings.Index(line, "#")
		if hash < 0 {
			continue
		}
		comment, code := strings.TrimSpace(line[hash:]), strings.TrimSpace(line[:hash])
		for j := i + 1; code == "" && j < len(lines); j++ {
			if next := strings.TrimSpace(lines[j]); next != "" && !strings.HasPrefix(next, "#") {
				code = next
			}
		}
		// The node is its key: its value may be what the op changed.
		if key, _, found := strings.Cut(code, ":"); found {
			code = key
		}
		out[comment] = code
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

const referenced = `Steps:
  - Send:
      Webhook:
        URL: ${WEBHOOK}
        Headers:
          - Name: X-A
            Value: ${HEADER_A}
  - Send:
      Discord:
        URL: file:/run/secrets/x
  - Filter:
      Builtin: {StationID: TEST-1}
`

// ${NAME} and file: text is never expanded, and survives every kind of op that
// does not remove the step it is in.
func TestOpsKeepReferences(t *testing.T) {
	const webhook, headerA, fileSecret = "${WEBHOOK}", "${HEADER_A}", "file:/run/secrets/x"
	for name, tc := range map[string]struct {
		ops string
		// gone are the references the op removes with their step; also are those it adds.
		gone, also []string
	}{
		"set":        {ops: `[{"op":"set","path":["Steps",2,"Filter","Builtin","StationID"],"value":"TEST-2"}]`},
		"unset":      {ops: `[{"op":"unset","path":["Steps",2,"Filter","Builtin","StationID"]}]`},
		"insertStep": {ops: `[{"op":"insertStep","index":0,"step":{"Filter":{"Builtin":{"StationID":"TEST-3"}}}}]`},
		"moveStep":   {ops: `[{"op":"moveStep","from":0,"to":2}]`},
		"moveFile":   {ops: `[{"op":"moveStep","from":1,"to":0}]`},
		"deleteStep": {ops: `[{"op":"deleteStep","index":2}]`},
		"deleteFile": {ops: `[{"op":"deleteStep","index":1}]`, gone: []string{fileSecret}},
		"deleteHook": {ops: `[{"op":"deleteStep","index":0}]`, gone: []string{webhook, headerA}},
		"insertItem": {ops: `[{"op":"insertItem","path":["Steps",0,"Send","Webhook","Headers"],"index":1,"value":{"Name":"X-B","Value":"b-value"}}]`, also: []string{"b-value"}},
		"moveItem": {ops: `[{"op":"insertItem","path":["Steps",0,"Send","Webhook","Headers"],"index":1,"value":{"Name":"X-B","Value":"b-value"}},` +
			`{"op":"moveItem","path":["Steps",0,"Send","Webhook","Headers"],"from":0,"to":1}]`, also: []string{"b-value"}},
		"setYAML": {ops: `[{"op":"setStepYAML","index":2,"yaml":"Filter:\n  Builtin:\n    StationID: TEST-4\n"}]`},
		"revert":  {ops: `[{"op":"set","path":["Steps",2,"Filter","Builtin","StationID"],"value":"TEST-2"},{"op":"revert","path":["Steps",2,"Filter","Builtin","StationID"]}]`},
	} {
		t.Run(name, func(t *testing.T) {
			got := string(edit(t, referenced, "", nil, tc.ops).Data)
			for _, want := range append([]string{webhook, headerA, fileSecret}, tc.also...) {
				if present := strings.Contains(got, want); present == contains(tc.gone, want) {
					t.Errorf("%s: present %v, but it should be %v:\n%s", want, present, !contains(tc.gone, want), got)
				}
			}
			if strings.Contains(got, "!kept") {
				t.Errorf("a marker was written:\n%s", got)
			}
		})
	}
}

// A step that is an alias of another is copied before it is changed, so the
// step it was an alias of stays as it was; and so does the one that has the anchor.
func TestAliasCopiedOnWrite(t *testing.T) {
	const running = `StationID: TEST-1
Steps:
  - &base
    Filter:
      Builtin: {StationID: TEST-1}
  - *base
  - Annotate:
      Tar1090: &adsb {URL: "http://adsb.invalid/"}
  - Annotate:
      Tar1090: *adsb
`
	got := edit(t, running, "", nil, `[{"op":"set","path":["Steps",1,"Filter","Builtin","StationID"],"value":"TEST-2"}]`)
	steps := config.StepNodes(got.Data)
	if len(steps) != 4 {
		t.Fatalf("%d steps:\n%s", len(steps), got.Data)
	}
	if !strings.Contains(string(got.Data), "StationID: TEST-1") || !strings.Contains(string(got.Data), "StationID: TEST-2") {
		t.Errorf("the first step changed with the second:\n%s", got.Data)
	}
	// Changing the one that holds the anchor must not change what is an alias of it.
	got = edit(t, running, "", nil, `[{"op":"set","path":["Steps",0,"Filter","Builtin","StationID"],"value":"TEST-9"}]`)
	if strings.Count(string(got.Data), "TEST-1") != 2 || strings.Count(string(got.Data), "TEST-9") != 1 {
		t.Errorf("the alias followed the change:\n%s", got.Data)
	}
	// A nested anchor, too.
	got = edit(t, running, "", nil, `[{"op":"set","path":["Steps",2,"Annotate","Tar1090","URL"],"value":"http://other.invalid/"}]`)
	if strings.Count(string(got.Data), "adsb.invalid") != 1 {
		t.Errorf("the alias of the anchor changed:\n%s", got.Data)
	}
	// Deleting or moving an anchor leaves no alias before it or without it, and
	// what the aliases stood for is still there.
	for _, tc := range []struct {
		ops   string
		steps int
		// adsb is how many steps have the address the anchor holds.
		adsb int
	}{
		{`[{"op":"deleteStep","index":0}]`, 3, 2},
		{`[{"op":"moveStep","from":0,"to":3}]`, 4, 2},
		{`[{"op":"moveStep","from":1,"to":0}]`, 4, 2},
		{`[{"op":"deleteStep","index":2}]`, 3, 1},
		{`[{"op":"moveStep","from":2,"to":3}]`, 4, 2},
	} {
		got = edit(t, running, "", nil, tc.ops)
		if _, _, err := config.CheckKeys(got.Data); err != nil {
			t.Errorf("%s: %v\n%s", tc.ops, err, got.Data)
		}
		if steps := config.StepNodes(got.Data); len(steps) != tc.steps {
			t.Errorf("%s: %d steps, want %d", tc.ops, len(steps), tc.steps)
		}
		if !strings.Contains(string(got.Data), "StationID: TEST-1\n") {
			t.Errorf("%s: the top-level StationID is gone:\n%s", tc.ops, got.Data)
		}
		var doc struct {
			Steps []struct {
				Annotate map[string]map[string]string `yaml:"Annotate"`
			} `yaml:"Steps"`
		}
		if err := yaml.Unmarshal(got.Data, &doc); err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, step := range doc.Steps {
			if step.Annotate["Tar1090"]["URL"] == "http://adsb.invalid/" {
				found++
			}
		}
		if found != tc.adsb {
			t.Errorf("%s: %d steps still have the address the anchor holds:\n%s", tc.ops, found, got.Data)
		}
	}
}

const twoHeaders = `Steps:
  - Send:
      Webhook:
        URL: https://hooks.invalid/a
        Headers:
          - Name: X-One
            Value: one-secret
          - Name: X-Two
            Value: two-secret
`

// An item takes its secret with it: nothing is addressed by position inside it.
func TestItemOpsKeepSecrets(t *testing.T) {
	headers := []any{"Steps", 0, "Send", "Webhook", "Headers"}
	path, _ := json.Marshal(headers)
	got := edit(t, twoHeaders, "", nil, `[{"op":"deleteItem","path":`+string(path)+`,"index":0}]`)
	if s := string(got.Data); !strings.Contains(s, "two-secret") || strings.Contains(s, "one-secret") {
		t.Errorf("after deleting the first:\n%s", s)
	}
	got = edit(t, twoHeaders, "", nil, `[{"op":"moveItem","path":`+string(path)+`,"from":1,"to":0}]`)
	s := string(got.Data)
	if strings.Index(s, "X-Two") > strings.Index(s, "X-One") || !strings.Contains(s, "Value: two-secret") || !strings.Contains(s, "Value: one-secret") {
		t.Errorf("after the move:\n%s", s)
	}
	if strings.Index(s, "two-secret") > strings.Index(s, "X-One") || strings.Index(s, "one-secret") < strings.Index(s, "X-One") {
		t.Errorf("a secret did not stay with its item:\n%s", s)
	}
	// A kept secret in a new item has nothing to keep: the secret is asked for.
	err := editErr(t, twoHeaders, `[{"op":"insertItem","path":`+string(path)+`,"index":0,"value":{"Name":"X","Value":{"$secret":"set"}}}]`)
	var needed *config.SecretNeededError
	if !errors.As(err, &needed) || !reflect.DeepEqual(needed.Paths, [][]any{{"Steps", 0, "Send", "Webhook", "Headers", 0, "Value"}}) {
		t.Errorf("error %T %v", err, err)
	}
}

// A page sends back what it was shown, which for an address holds its host: that is the kept marker too, and any other
// key beside it is not.
func TestKeptMarkerWithAHostRestoresSecret(t *testing.T) {
	url := `["Steps",0,"Send","Webhook","URL"]`
	got := edit(t, twoHeaders, "", nil, `[{"op":"set","path":`+url+`,"value":{"$secret":"set","host":"https://hooks.invalid"}}]`)
	if !strings.Contains(string(got.Data), "https://hooks.invalid/a") || strings.Contains(string(got.Data), "!kept") || strings.Contains(string(got.Data), "host") {
		t.Errorf("the address was not kept:\n%s", got.Data)
	}
	if err := editErr(t, twoHeaders, `[{"op":"set","path":`+url+`,"value":{"$secret":"set","host":"https://hooks.invalid","path":"/b"}}]`); err == nil {
		t.Error("a marker with another key was taken as the kept one")
	}
}

// {"$secret":"set"} and !kept put back the secret that is there, and only that.
func TestKeptTagRestoresSecret(t *testing.T) {
	got := edit(t, twoHeaders, "", nil, `[{"op":"set","path":["Steps",0,"Send","Webhook","Headers",1,"Value"],"value":{"$secret":"set"}}]`)
	if !strings.Contains(string(got.Data), "two-secret") || strings.Contains(string(got.Data), "!kept") {
		t.Errorf("the secret was not kept:\n%s", got.Data)
	}
	step := "Send:\n  Webhook:\n    URL: https://hooks.invalid/a\n    Headers:\n      - Name: X-One\n        Value: !kept\n      - Name: X-Two\n        Value: new-secret\n"
	text, _ := json.Marshal(step)
	got = edit(t, twoHeaders, "", nil, `[{"op":"setStepYAML","index":0,"yaml":`+string(text)+`}]`)
	s := string(got.Data)
	if !strings.Contains(s, "one-secret") || !strings.Contains(s, "new-secret") || strings.Contains(s, "two-secret") || strings.Contains(s, "!kept") {
		t.Errorf("setStepYAML:\n%s", s)
	}
	// A kept secret does not go to another address: it is asked for again.
	moved, _ := json.Marshal(strings.Replace(step, "hooks.invalid/a", "hooks.invalid/b", 1))
	err := editErr(t, twoHeaders, `[{"op":"setStepYAML","index":0,"yaml":`+string(moved)+`}]`)
	var needed *config.SecretNeededError
	if !errors.As(err, &needed) || !reflect.DeepEqual(needed.Paths, [][]any{{"Steps", 0, "Send", "Webhook", "Headers", 0, "Value"}}) {
		t.Errorf("a changed address kept a secret: %T %v", err, err)
	}
	// Not where the setting is no secret.
	var refused *config.OpError
	err = editErr(t, twoHeaders, `[{"op":"set","path":["Steps",0,"Send","Webhook","Headers",1,"Name"],"value":{"$secret":"set"}}]`)
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "is not a secret") {
		t.Errorf("a name that is kept: %T %v", err, err)
	}
	// Not where nothing is there: the third header has no secret to keep.
	for _, text := range []string{
		`[{"op":"insertItem","path":["Steps",0,"Send","Webhook","Headers"],"index":2,"value":{"Name":"X","Value":{"$secret":"set"}}}]`,
		`[{"op":"setStepYAML","index":0,"yaml":"Send:\n  Webhook:\n    Headers:\n      - Name: X-One\n        Value: !kept\n      - Name: X-Two\n        Value: !kept\n      - Name: X-Three\n        Value: !kept\n"}]`,
	} {
		err := editErr(t, twoHeaders, text)
		if !errors.As(err, &needed) || !reflect.DeepEqual(needed.Paths, [][]any{{"Steps", 0, "Send", "Webhook", "Headers", 2, "Value"}}) {
			t.Errorf("%s: %T %v", text, err, err)
		}
	}
	// A real key written as !kept where the file has no literal secret is asked for.
	err = editErr(t, referenced, `[{"op":"setStepYAML","index":0,"yaml":"Send:\n  Webhook:\n    URL: ${WEBHOOK}\n    Headers:\n      - Name: X-A\n        Value: !kept\n"}]`)
	if !errors.As(err, &needed) || needed.Index != 0 {
		t.Errorf("!kept over a reference: %T %v", err, err)
	}
}

// A file with Windows line ends is edited and written with them, and a config
// with nothing in it is a mapping to start from.
func TestOpsWindowsLineEnds(t *testing.T) {
	running := strings.ReplaceAll("# note\nSteps:\n  - Filter:\n      Builtin: {StationID: TEST-1}\n", "\n", "\r\n")
	got := edit(t, running, "", nil, `[{"op":"set","path":["Steps",0,"Filter","Builtin","StationID"],"value":"TEST-2"}]`)
	s := string(got.Data)
	if !strings.Contains(s, "# note\r\n") || strings.Contains(strings.ReplaceAll(s, "\r\n", ""), "\n") {
		t.Errorf("line ends: %q", s)
	}
	got = edit(t, "", "", nil, `[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"warn"},{"op":"insertStep","index":0,"step":{"Filter":{"Builtin":{"StationID":"A"}}}}]`)
	if _, _, err := config.CheckKeys(got.Data); err != nil || len(config.StepNodes(got.Data)) != 1 {
		t.Errorf("from nothing: %v\n%s", err, got.Data)
	}
}

// A value that reads like another type is written as the text it is.
func TestSetKeepsTextAsText(t *testing.T) {
	got := edit(t, "Steps: []\n", "", nil, `[{"op":"set","path":["ACARSProcessorSettings","Timezone"],"value":"yes"},{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"123"},{"op":"set","path":["ACARSProcessorSettings","Database","Enabled"],"value":true}]`)
	s := string(got.Data)
	if !strings.Contains(s, `"yes"`) || !strings.Contains(s, `"123"`) || !strings.Contains(s, "Enabled: true") {
		t.Errorf("%s", s)
	}
}
