package config_test

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// updating is the -update flag that testutil defines.
func updating() bool { return flag.Lookup("update").Value.String() == "true" }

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
	// Each comment of the original is in the result, but those on what was removed.
	removed := []string{"# Step four: write lines.", "# kept beside the config", "# second header"}
	for _, line := range strings.Split(running, "\n") {
		if i := strings.Index(line, "#"); i >= 0 {
			comment := strings.TrimSpace(line[i:])
			if !strings.Contains(string(got.Data), comment) && !contains(removed, comment) {
				t.Errorf("the comment %q is gone", comment)
			}
		}
	}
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

// ${NAME} and file: text is never expanded, and survives every kind of op.
func TestOpsKeepReferences(t *testing.T) {
	for name, text := range map[string]string{
		"set":        `[{"op":"set","path":["Steps",2,"Filter","Builtin","StationID"],"value":"TEST-2"}]`,
		"unset":      `[{"op":"unset","path":["Steps",2,"Filter","Builtin","StationID"]}]`,
		"insertStep": `[{"op":"insertStep","index":0,"step":{"Filter":{"Builtin":{"StationID":"TEST-3"}}}}]`,
		"moveStep":   `[{"op":"moveStep","from":0,"to":2}]`,
		"deleteStep": `[{"op":"deleteStep","index":2}]`,
		"insertItem": `[{"op":"insertItem","path":["Steps",0,"Send","Webhook","Headers"],"index":1,"value":{"Name":"X-B","Value":"${HEADER_B}"}}]`,
		"moveItem":   `[{"op":"insertItem","path":["Steps",0,"Send","Webhook","Headers"],"index":1,"value":{"Name":"X-B","Value":"${HEADER_B}"}},{"op":"moveItem","path":["Steps",0,"Send","Webhook","Headers"],"from":0,"to":1}]`,
		"setYAML":    `[{"op":"setStepYAML","index":2,"yaml":"Filter:\n  Builtin:\n    StationID: TEST-4\n"}]`,
		"revert":     `[{"op":"set","path":["Steps",2,"Filter","Builtin","StationID"],"value":"TEST-2"},{"op":"revert","path":["Steps",2,"Filter","Builtin","StationID"]}]`,
	} {
		t.Run(name, func(t *testing.T) {
			got := edit(t, referenced, "", nil, text)
			for _, want := range []string{"${WEBHOOK}"} {
				if name != "deleteStep" || want != "" {
					if !strings.Contains(string(got.Data), want) {
						t.Errorf("%s is gone:\n%s", want, got.Data)
					}
				}
			}
			if !strings.Contains(string(got.Data), "file:/run/secrets/x") {
				t.Errorf("the file: secret is gone:\n%s", got.Data)
			}
			if strings.Contains(string(got.Data), "!kept") {
				t.Errorf("a marker was written:\n%s", got.Data)
			}
		})
	}
}

// A step that is an alias of another is copied before it is changed, so the
// step it was an alias of stays as it was; and so does the one that has the anchor.
func TestAliasCopiedOnWrite(t *testing.T) {
	const running = `Steps:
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
	if strings.Count(string(got.Data), "TEST-1") != 1 || strings.Count(string(got.Data), "TEST-9") != 1 {
		t.Errorf("the alias followed the change:\n%s", got.Data)
	}
	// A nested anchor, too.
	got = edit(t, running, "", nil, `[{"op":"set","path":["Steps",2,"Annotate","Tar1090","URL"],"value":"http://other.invalid/"}]`)
	if strings.Count(string(got.Data), "adsb.invalid") != 1 {
		t.Errorf("the alias of the anchor changed:\n%s", got.Data)
	}
	// Deleting or moving an anchor leaves no alias before it or without it.
	for _, text := range []string{`[{"op":"deleteStep","index":0}]`, `[{"op":"moveStep","from":0,"to":3}]`, `[{"op":"moveStep","from":1,"to":0}]`} {
		got = edit(t, running, "", nil, text)
		if _, _, err := config.CheckKeys(got.Data); err != nil {
			t.Errorf("%s: %v\n%s", text, err, got.Data)
		}
		if steps := config.StepNodes(got.Data); len(steps) != 4 && text[1:12] != `{"op":"dele` {
			t.Errorf("%s: %d steps", text, len(steps))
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
	// A kept secret in a new item has nothing to keep.
	err := editErr(t, twoHeaders, `[{"op":"insertItem","path":`+string(path)+`,"index":0,"value":{"Name":"X","Value":{"$secret":"set"}}}]`)
	var opErr *config.OpError
	if !errors.As(err, &opErr) {
		t.Errorf("error %T %v", err, err)
	}
}

// {"$secret":"set"} and !kept put back the secret that is there, and only that.
func TestKeptTagRestoresSecret(t *testing.T) {
	got := edit(t, twoHeaders, "", nil, `[{"op":"set","path":["Steps",0,"Send","Webhook","Headers",1,"Value"],"value":{"$secret":"set"}}]`)
	if !strings.Contains(string(got.Data), "two-secret") || strings.Contains(string(got.Data), "!kept") {
		t.Errorf("the secret was not kept:\n%s", got.Data)
	}
	text, _ := json.Marshal("Send:\n  Webhook:\n    URL: https://hooks.invalid/b\n    Headers:\n      - Name: X-One\n        Value: !kept\n      - Name: X-Two\n        Value: new-secret\n")
	got = edit(t, twoHeaders, "", nil, `[{"op":"setStepYAML","index":0,"yaml":`+string(text)+`}]`)
	s := string(got.Data)
	if !strings.Contains(s, "one-secret") || !strings.Contains(s, "new-secret") || strings.Contains(s, "two-secret") || strings.Contains(s, "!kept") || !strings.Contains(s, "hooks.invalid/b") {
		t.Errorf("setStepYAML:\n%s", s)
	}
	// Not where the setting is no secret, and not where nothing is there.
	for _, text := range []string{
		`[{"op":"set","path":["Steps",0,"Send","Webhook","Headers",1,"Name"],"value":{"$secret":"set"}}]`,
		`[{"op":"set","path":["Steps",0,"Send","Webhook","Headers",5],"value":{"Name":"X","Value":{"$secret":"set"}}}]`,
		`[{"op":"setStepYAML","index":0,"yaml":"Send:\n  Webhook:\n    Headers:\n      - Name: X\n        Value: !kept\n      - Name: Y\n        Value: !kept\n      - Name: Z\n        Value: !kept\n"}]`,
	} {
		if err := editErr(t, twoHeaders, text); err == nil {
			t.Errorf("%s was accepted", text)
		}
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
