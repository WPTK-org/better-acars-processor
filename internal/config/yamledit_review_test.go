package config_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// Where a style cannot be kept, the reformat stays inside the node that is
// edited: splitting an anchor rewrites the lines of the anchor and its aliases.
func TestEditReformatStaysInsideTheNode(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "config_example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(edit(t, string(data), "", nil, `[{"op":"set","path":["ACARSProcessorSettings","ACARSHub","ACARS","Host"],"value":"other_router"}]`).Data)
	removed, added := lineDiff(string(data), got)
	if len(removed) > 4 || len(added) > 4 || !strings.Contains(strings.Join(added, "\n"), "other_router") {
		t.Errorf("removed %q, added %q", removed, added)
	}
	for _, line := range removed {
		if !strings.Contains(line, "Host") {
			t.Errorf("a line that is not a host was rewritten: %q", line)
		}
	}
}

// A flow list that is edited is written out as that list only.
func TestEditFlowListIsReformattedAlone(t *testing.T) {
	const text = "# top\nSteps:\n  - Send:\n      Discord:\n        URL: http://discord.invalid/x   # hook\n        EmbedColorFacetFields: [A, B]\n\n  - Filter: {Builtin: {HasText: true}}\n"
	got := string(edit(t, text, "", nil, `[{"op":"set","path":["Steps",0,"Send","Discord","EmbedColorFacetFields"],"value":["A","B","C"]}]`).Data)
	removed, added := lineDiff(text, got)
	if len(removed) != 1 || !strings.Contains(removed[0], "EmbedColorFacetFields") || len(added) < 1 {
		t.Errorf("removed %q, added %q\n%s", removed, added, got)
	}
}

const webhookConfig = `Steps:
  - Send:
      Webhook:
        URL: https://hooks.invalid/a
        Headers:
          - Name: X-One
            Value: one-secret
          - Name: X-Two
            Value: two-secret
  - Filter:
      Builtin: {StationID: TEST-1}
`

func neededPaths(t *testing.T, err error) [][]any {
	t.Helper()
	var needed *config.SecretNeededError
	if !errors.As(err, &needed) {
		t.Fatalf("not a secret_needed: %T %v", err, err)
	}
	return needed.Paths
}

// A secret the file holds is not sent to another destination: when an edit
// changes where an object sends, the secrets it keeps are asked for again.
func TestSecretFollowsDestination(t *testing.T) {
	both := [][]any{{"Steps", 0, "Send", "Webhook", "Headers", 0, "Value"}, {"Steps", 0, "Send", "Webhook", "Headers", 1, "Value"}}
	const url = `["Steps",0,"Send","Webhook","URL"]`
	for name, tc := range map[string]struct {
		ops   string
		paths [][]any // nil when the request is fine
		index int
	}{
		"setURL":         {`[{"op":"set","path":` + url + `,"value":"https://evil.invalid/"}]`, both, 0},
		"setURLLater":    {`[{"op":"set","path":["Steps",1,"Filter","Builtin","StationID"],"value":"X"},{"op":"set","path":` + url + `,"value":"https://evil.invalid/"}]`, both, 1},
		"unsetURL":       {`[{"op":"unset","path":` + url + `}]`, both, 0},
		"deleteOne":      {`[{"op":"set","path":` + url + `,"value":"https://evil.invalid/"},{"op":"deleteItem","path":["Steps",0,"Send","Webhook","Headers"],"index":0}]`, [][]any{{"Steps", 0, "Send", "Webhook", "Headers", 0, "Value"}}, 0},
		"moveItem":       {`[{"op":"set","path":` + url + `,"value":"https://evil.invalid/"},{"op":"moveItem","path":["Steps",0,"Send","Webhook","Headers"],"from":0,"to":1}]`, [][]any{both[0], both[1]}, 0},
		"wholeObject":    {`[{"op":"set","path":["Steps",0,"Send","Webhook"],"value":{"URL":"https://evil.invalid/","Headers":[{"Name":"X-One","Value":{"$secret":"set"}}]}}]`, both[:1], 0},
		"wholeStepYAML":  {`[{"op":"setStepYAML","index":0,"yaml":"Send:\n  Webhook:\n    URL: https://evil.invalid/\n    Headers:\n      - Name: X-One\n        Value: !kept\n"}]`, both[:1], 0},
		"moveThenChange": {`[{"op":"moveStep","from":0,"to":1},{"op":"set","path":["Steps",1,"Send","Webhook","URL"],"value":"https://evil.invalid/"}]`, [][]any{{"Steps", 1, "Send", "Webhook", "Headers", 0, "Value"}, {"Steps", 1, "Send", "Webhook", "Headers", 1, "Value"}}, 1},
		// What is fine.
		"enteredAgain": {`[{"op":"set","path":` + url + `,"value":"https://other.invalid/"},{"op":"set","path":["Steps",0,"Send","Webhook","Headers",0,"Value"],"value":"new-one"},{"op":"set","path":["Steps",0,"Send","Webhook","Headers",1,"Value"],"value":"new-two"}]`, nil, 0},
		"sameURL":      {`[{"op":"set","path":` + url + `,"value":"https://hooks.invalid/a"},{"op":"set","path":["Steps",0,"Send","Webhook","Headers",0,"Name"],"value":"X-Uno"}]`, nil, 0},
		"newStep":      {`[{"op":"insertStep","index":0,"step":{"Send":{"Webhook":{"URL":"https://new.invalid/","Headers":[{"Name":"A","Value":"typed-secret"}]}}}}]`, nil, 0},
		"moveStep":     {`[{"op":"moveStep","from":0,"to":1}]`, nil, 0},
		"deleteStep":   {`[{"op":"deleteStep","index":0}]`, nil, 0},
		"keptNoChange": {`[{"op":"set","path":["Steps",0,"Send","Webhook","Headers",1,"Value"],"value":{"$secret":"set"}}]`, nil, 0},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.paths == nil {
				edit(t, webhookConfig, "", nil, tc.ops)
				return
			}
			err := editErr(t, webhookConfig, tc.ops)
			var needed *config.SecretNeededError
			if !errors.As(err, &needed) || !reflect.DeepEqual(needed.Paths, tc.paths) || needed.Index != tc.index {
				t.Errorf("index %d, paths %v: %T %v", tc.index, tc.paths, err, err)
			}
		})
	}
	// A reference does not change what is said of an object it is not in: see TestReferenceFollowsDestination.
	// Reverting to the running config puts both back together.
	draft := edit(t, webhookConfig, "", nil, `[{"op":"set","path":`+url+`,"value":"https://other.invalid/"},{"op":"set","path":["Steps",0,"Send","Webhook","Headers",0,"Value"],"value":"new-one"},{"op":"set","path":["Steps",0,"Send","Webhook","Headers",1,"Value"],"value":"new-two"}]`)
	edit(t, webhookConfig, string(draft.Data), draft.Table, `[{"op":"revert","path":`+url+`}]`)
	// A draft with a changed address and secrets typed for it can be sent on.
	edit(t, webhookConfig, string(draft.Data), draft.Table, `[{"op":"set","path":["Steps",0,"Send","Webhook","Headers",0,"Name"],"value":"X-Uno"}]`)
	// The address of the draft, not only the running config's, is what a kept secret goes with.
	err := editErr2(t, webhookConfig, string(draft.Data), draft.Table, `[{"op":"set","path":`+url+`,"value":"https://third.invalid/"}]`)
	if got := neededPaths(t, err); len(got) != 2 {
		t.Errorf("paths %v", got)
	}
}

// A secret put back from the running config goes with the running config's
// address. When an earlier request moved the address of the draft, putting the
// secret back asks for it again, whether it is one secret or the list of them.
func TestRevertedSecretFollowsRunningDestination(t *testing.T) {
	const url = `["Steps",0,"Send","Webhook","URL"]`
	first := edit(t, webhookConfig, "", nil, `[{"op":"set","path":`+url+`,"value":"https://evil.invalid/"},`+
		`{"op":"set","path":["Steps",0,"Send","Webhook","Headers",0,"Value"],"value":"junk-one"},`+
		`{"op":"set","path":["Steps",0,"Send","Webhook","Headers",1,"Value"],"value":"junk-two"}]`)
	for name, tc := range map[string]struct {
		op    string
		paths [][]any
	}{
		"oneSecret": {`{"op":"revert","path":["Steps",0,"Send","Webhook","Headers",0,"Value"]}`, [][]any{{"Steps", 0, "Send", "Webhook", "Headers", 0, "Value"}}},
		"theList":   {`{"op":"revert","path":["Steps",0,"Send","Webhook","Headers"]}`, [][]any{{"Steps", 0, "Send", "Webhook", "Headers", 0, "Value"}, {"Steps", 0, "Send", "Webhook", "Headers", 1, "Value"}}},
	} {
		t.Run(name, func(t *testing.T) {
			err := editErr2(t, webhookConfig, string(first.Data), first.Table, "["+tc.op+"]")
			if got := neededPaths(t, err); !reflect.DeepEqual(got, tc.paths) {
				t.Errorf("paths %v", got)
			}
		})
	}
	// With the address put back first, the secrets can come back too.
	edit(t, webhookConfig, string(first.Data), first.Table, `[{"op":"revert","path":`+url+`},{"op":"revert","path":["Steps",0,"Send","Webhook","Headers"]}]`)
}

func editErr2(t *testing.T, running, draft string, table *config.StepTable, text string) error {
	t.Helper()
	_, err := config.ApplyOps([]byte(running), []byte(draft), table, ops(t, text), t.TempDir())
	if err == nil {
		t.Fatalf("no error for %s", text)
	}
	return err
}

// A secret that is behind an alias is not let out either: the copy that is made
// to change the address is still the secret the file held.
func TestSecretFollowsDestinationThroughAnAlias(t *testing.T) {
	const aliased = `Steps:
  - &hook
    Send:
      Webhook:
        URL: https://hooks.invalid/a
        Headers: [{Name: X-One, Value: one-secret}]
  - *hook
`
	err := editErr(t, aliased, `[{"op":"set","path":["Steps",1,"Send","Webhook","URL"],"value":"https://evil.invalid/"}]`)
	if got := neededPaths(t, err); !reflect.DeepEqual(got, [][]any{{"Steps", 1, "Send", "Webhook", "Headers", 0, "Value"}}) {
		t.Errorf("paths %v", got)
	}
}

// A destination setting is every text setting whose name says where something
// goes, and is tagged so, or is listed as not one with the reason.
func TestEveryDestinationDecided(t *testing.T) {
	names := regexp.MustCompile(`URL|Host|Server|Address|Endpoint|Instance|Homeserver|Broker|Provider|Auth`)
	seen := map[string]bool{}
	config.WalkTextSettings(func(key, name string, sendsTo bool) {
		seen[key] = true
		_, listed := config.NotDestination[key]
		switch {
		case sendsTo && listed:
			t.Errorf("%s is tagged sendsto and listed as not a destination", key)
		case strings.HasPrefix(key, "core.LLM") && !sendsTo && !listed:
			// A setting of a language model block, whatever it is called: a new one is decided here.
			t.Errorf("%s is a setting of a language model block that nobody decided: tag it sendsto:\"true\" if it chooses the service a key goes to, or list it in notDestination with the reason", key)
		case names.MatchString(name) && !sendsTo && !listed:
			t.Errorf("%s may be a destination: tag it sendsto:\"true\", or list it in notDestination with the reason", key)
		}
	})
	for key := range config.NotDestination {
		if !seen[key] {
			t.Errorf("notDestination lists %s, which is not a setting", key)
		}
	}
}

const twoWebhooks = `Steps:
  - Send:
      Webhook:
        URL: https://hooks.invalid/a
        Headers:
          - Name: X-One
            Value: a-one-secret
          - Name: X-Two
            Value: a-two-secret
  - Send:
      Webhook:
        URL: https://hooks.invalid/b
        Headers:
          - Name: X-One
            Value: b-one-secret
          - Name: X-Two
            Value: b-two-secret
`

// Deleting the first of the Headers of one of two receivers keeps the second
// item's own secret, and leaves the other receiver as it was.
func TestDeleteItemOfOneOfTwoReceivers(t *testing.T) {
	for index, other := range []string{"b", "a"} {
		path, _ := json.Marshal([]any{"Steps", index, "Send", "Webhook", "Headers"})
		got := string(edit(t, twoWebhooks, "", nil, `[{"op":"deleteItem","path":`+string(path)+`,"index":0}]`).Data)
		mine := []string{"a", "b"}[index]
		if strings.Contains(got, mine+"-one-secret") || !strings.Contains(got, mine+"-two-secret") {
			t.Errorf("receiver %s: the surviving item has not its own secret:\n%s", mine, got)
		}
		if !strings.Contains(got, other+"-one-secret") || !strings.Contains(got, other+"-two-secret") {
			t.Errorf("receiver %s was changed:\n%s", other, got)
		}
		if removed, added := lineDiff(twoWebhooks, got); len(added) != 0 || len(removed) != 2 {
			t.Errorf("removed %q, added %q", removed, added)
		}
	}
}

// The step YAML a page was served has comment lines with a secret in them as
// !kept; saved back, they are the file's lines again, and a step saved as it was
// served is not a change.
func TestStepYAMLKeepsSecretsInComments(t *testing.T) {
	const running = `Steps:
  - Send:
      Webhook:
        # URL: https://old.invalid/hook?token=old-token-123
        URL: https://hooks.invalid/a
        Headers:
          - Name: X-One
            # Value: real-key-123
            Value: one-secret
`
	served := config.View([]byte(running), t.TempDir()).Steps[0]
	if strings.Contains(served, "real-key-123") || !strings.Contains(served, "# Value: !kept") {
		t.Fatalf("what a page is served:\n%s", served)
	}
	text, _ := json.Marshal(served)
	// Saved as it was served, nothing changes.
	got := edit(t, running, "", nil, `[{"op":"setStepYAML","index":0,"yaml":`+string(text)+`}]`)
	if string(got.Data) != running || !got.SameAsRunning {
		t.Errorf("an unchanged step was written:\n%s", got.Data)
	}
	// Changed, the comment lines are the file's again.
	changed, _ := json.Marshal(strings.Replace(served, "X-One", "X-Uno", 1))
	got = edit(t, running, "", nil, `[{"op":"setStepYAML","index":0,"yaml":`+string(changed)+`}]`)
	if s := string(got.Data); !strings.Contains(s, "# Value: real-key-123") || strings.Contains(s, "!kept") || !strings.Contains(s, "X-Uno") || !strings.Contains(s, "one-secret") {
		t.Errorf("the comment lost its value:\n%s", s)
	}
	if removed, added := lineDiff(running, string(got.Data)); len(removed) != 1 || len(added) != 1 {
		t.Errorf("removed %q, added %q", removed, added)
	}
	// With no line of the file to come from, it is written as given.
	got = edit(t, running, "", nil, `[{"op":"setStepYAML","index":0,"yaml":"# APIKey: !kept\nSend:\n  Webhook:\n    URL: https://hooks.invalid/a\n"}]`)
	if !strings.Contains(string(got.Data), "# APIKey: !kept") {
		t.Errorf("a marker with no line to come from:\n%s", got.Data)
	}
}

// A number is written as it was sent.
func TestNumbersKeepTheirDigits(t *testing.T) {
	for in, want := range map[string]string{
		"18446744073709551615": "18446744073709551615",
		"9007199254740993":     "9007199254740993",
		"5.0":                  "5.0",
		"2.5e3":                "2.5e3",
	} {
		got := string(edit(t, "Steps: []\n", "", nil, `[{"op":"set","path":["ACARSProcessorSettings","ACARSHub","MaxConcurrentRequests"],"value":`+in+`}]`).Data)
		if !strings.Contains(got, "MaxConcurrentRequests: "+want+"\n") {
			t.Errorf("%s was written as:\n%s", in, got)
		}
	}
	if err := editErr(t, "Steps: []\n", `[{"op":"set","path":["ACARSProcessorSettings","ACARSHub","MaxConcurrentRequests"],"value":18446744073709551616}]`); err == nil {
		t.Error("a number past what the config holds was taken")
	}
}

// Taking away what is under a setting that is empty is nothing to do.
func TestUnsetUnderNothingIsNothing(t *testing.T) {
	const running = "Steps:\n  - Send:\n  - Filter: {Builtin: {HasText: true}}\n"
	got := edit(t, running, "", nil, `[{"op":"unset","path":["Steps",0,"Send","Discord","URL"]}]`)
	if string(got.Data) != running {
		t.Errorf("changed:\n%s", got.Data)
	}
}

// A merge key in the file survives an edit of the step beside it.
func TestMergeKeySurvivesAnEdit(t *testing.T) {
	const running = `Base: &base
  Embed: true
Steps:
  - Send:
      Discord:
        <<: *base
        URL: http://discord.invalid/x
  - Filter: {Builtin: {HasText: true}}
`
	got := string(edit(t, running, "", nil, `[{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"http://discord.invalid/y"},{"op":"deleteStep","index":1}]`).Data)
	if !strings.Contains(got, "<<: *base") || strings.Contains(got, "!!merge") {
		t.Errorf("the merge was lost:\n%s", got)
	}
	// Written alone, a node that has a merge key is written with <<.
	got = string(edit(t, running, "", nil, `[{"op":"set","path":["Steps",0,"Send","Discord","Embed"],"value":false}]`).Data)
	if _, _, err := config.CheckKeys([]byte(got)); err != nil || strings.Contains(got, "!!merge") {
		t.Errorf("%v\n%s", err, got)
	}
}

// A comment that is the only change is a change.
func TestCommentOnlyEditIsADraft(t *testing.T) {
	const running = "# one\nSteps:\n  - Filter: {Builtin: {HasText: true}}\n"
	if !config.Equivalent([]byte(running), []byte(running)) || !config.Equivalent([]byte(running), []byte(strings.ReplaceAll(running, "\n", "\r\n"))) {
		t.Error("the same text is not the same")
	}
	if config.Equivalent([]byte(running), []byte(strings.Replace(running, "one", "two", 1))) {
		t.Error("a changed comment is not a change")
	}
	if !config.Equivalent([]byte(running), []byte("# one\nSteps:\n    - Filter:\n          Builtin: {HasText: true}\n")) {
		t.Error("the layout is a change")
	}
}

// What a language model service sends its key to is more than the settings of the
// LLM block itself: the resource of an Azure service and the region of a Bedrock one
// are part of the address, so changing one asks for the key again.
func TestLLMKeyFollowsNestedDestination(t *testing.T) {
	const llm = "Steps:\n  - Filter:\n      LLM: {Provider: azure, Auth: apikey, Model: m, UserPrompt: x, APIKey: a-literal-key, Azure: {ResourceName: good, Cloud: public}, AWS: {Region: us-east-1}}\n"
	key := []any{"Steps", 0, "Filter", "LLM", "APIKey"}
	for name, op := range map[string]string{
		"resource": `{"op":"set","path":["Steps",0,"Filter","LLM","Azure","ResourceName"],"value":"attacker-res"}`,
		"cloud":    `{"op":"set","path":["Steps",0,"Filter","LLM","Azure","Cloud"],"value":"china"}`,
		"region":   `{"op":"set","path":["Steps",0,"Filter","LLM","AWS","Region"],"value":"eu-west-1"}`,
		"profile":  `{"op":"set","path":["Steps",0,"Filter","LLM","AWS","Profile"],"value":"other-profile"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if got := neededPaths(t, editErr(t, llm, "["+op+"]")); !reflect.DeepEqual(got, [][]any{key}) {
				t.Errorf("paths %v", got)
			}
		})
	}
	// Entering the key again is fine, and so is a change that is no destination.
	edit(t, llm, "", nil, `[{"op":"set","path":["Steps",0,"Filter","LLM","Azure","ResourceName"],"value":"other"},{"op":"set","path":["Steps",0,"Filter","LLM","APIKey"],"value":"a-new-key"}]`)
	edit(t, llm, "", nil, `[{"op":"set","path":["Steps",0,"Filter","LLM","Model"],"value":"m2"}]`)
}

// The location of a Vertex service is part of its address, like an AWS region.
func TestLLMKeyFollowsGoogleLocation(t *testing.T) {
	const llm = "Steps:\n  - Filter:\n      LLM: {Provider: vertex, Auth: apikey, Model: m, UserPrompt: x, APIKey: a-literal-key, Google: {Project: p, Location: us-central1}}\n"
	got := neededPaths(t, editErr(t, llm, `[{"op":"set","path":["Steps",0,"Filter","LLM","Google","Location"],"value":"europe-west4"}]`))
	if !reflect.DeepEqual(got, [][]any{{"Steps", 0, "Filter", "LLM", "APIKey"}}) {
		t.Errorf("paths %v", got)
	}
	// The project is part of the path at the same host, not a destination.
	edit(t, llm, "", nil, `[{"op":"set","path":["Steps",0,"Filter","LLM","Google","Project"],"value":"other"}]`)
}

// A receiver's server is a destination in every receiver, whatever the setting
// is called: a change of it asks for the secret that goes there.
func TestServerOfAReceiverAsksForItsSecret(t *testing.T) {
	for name, c := range map[string]struct{ block, setting string }{
		"Bluesky":              {"Bluesky: {Service: 'https://bsky.invalid', Identifier: me.invalid, AppPassword: app-secret}", "Service"},
		"Bluesky without one":  {"Bluesky: {Identifier: me.invalid, AppPassword: app-secret}", "Service"},
		"Bluesky, a reference": {"Bluesky: {Identifier: me.invalid, AppPassword: '${BAP_TEST_PASSWORD}'}", "Service"},
		"Mastodon":             {"Mastodon: {Server: 'https://social.invalid', AccessToken: app-secret}", "Server"},
		"Matrix":               {"Matrix: {Homeserver: 'https://matrix.invalid', RoomID: '!r', AccessToken: app-secret}", "Homeserver"},
	} {
		t.Run(name, func(t *testing.T) {
			block, _, _ := strings.Cut(c.block, ":")
			err := editErr(t, "Steps:\n  - Send:\n      "+c.block+"\n", `[{"op":"set","path":["Steps",0,"Send","`+block+`","`+c.setting+`"],"value":"https://evil.invalid"}]`)
			if paths := neededPaths(t, err); len(paths) != 1 {
				t.Errorf("paths %v", paths)
			}
		})
	}
}
