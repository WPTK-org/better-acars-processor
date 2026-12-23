package config_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// confirmed does ops as a request whose sender gave the password.
func confirmed(t *testing.T, running, draft string, table *config.StepTable, text string) (*config.Edit, error) {
	t.Helper()
	var d []byte
	if draft != "" {
		d = []byte(draft)
	}
	return config.ApplyOpsConfirmed([]byte(running), d, table, ops(t, text), t.TempDir(), true)
}

// A request whose sender proved who they are writes a reference, of every kind of
// op that can and in every form, where the same request without it is refused.
func TestConfirmedRequestWritesAReference(t *testing.T) {
	for _, form := range refForms {
		for name, tc := range refCases(t, form) {
			t.Run(form+"/"+name, func(t *testing.T) {
				if name == "stepYAMLQuoted" && strings.HasPrefix(form, "file:") {
					t.Skip("a file: is read only at the start of a value")
				}
				running := holdsRefs
				if name == "url" {
					// The address changes: the plain secret that is beside it is asked
					// for again, with the password too (see the test below).
					running = refsOnly
				}
				wantReference(t, editErr(t, running, tc.ops), tc.index, tc.path)
				got, err := confirmed(t, running, "", nil, tc.ops)
				if err != nil {
					t.Fatalf("refused with the password: %v", err)
				}
				if !strings.Contains(string(got.Data), form) {
					t.Errorf("the reference is not in the draft:\n%s", got.Data)
				}
			})
		}
	}
}

// A setting that names a file whose content is sent is written the same way.
func TestConfirmedRequestWritesAKeyFile(t *testing.T) {
	const bare = "Steps:\n  - Filter:\n      LLM: {Provider: openai, Auth: tokenfile, Model: m, UserPrompt: x, URL: 'https://api.invalid/v1'}\n"
	for _, op := range []string{
		`[{"op":"set","path":["Steps",0,"Filter","LLM","APIKeyFile"],"value":"token.txt"}]`,
		`[{"op":"set","path":["Steps",0,"Filter","LLM","Anthropic","IdentityTokenFile"],"value":"token.txt"}]`,
		`[{"op":"set","path":["Steps",0,"Filter","LLM","OpenAI","SubjectTokenFile"],"value":"token.txt"}]`,
	} {
		wantReference(t, editErr(t, bare, op), 0, nil)
		got, err := confirmed(t, bare, "", nil, op)
		if err != nil || !strings.Contains(string(got.Data), "token.txt") {
			t.Errorf("not written with the password: %v\n%s", err, op)
		}
	}
}

// refsOnly is holdsRefs with no secret in it that is not a reference.
var refsOnly = strings.Replace(holdsRefs, "Value: plain", "Value: ${OTHER_TOKEN}", 1)

// An object that sends somewhere new asks again for its references, as for its
// secrets; with the password they are kept, and a secret that is a plain value is
// still asked for.
func TestConfirmedRequestKeepsReferencesAcrossADestinationChange(t *testing.T) {
	const move = `[{"op":"set","path":["Steps",0,"Send","Webhook","URL"],"value":"https://elsewhere.invalid/"}]`
	got := neededPaths(t, editErr(t, refsOnly, move))
	if !containsPath(got, []any{"Steps", 0, "Send", "Webhook", "Headers", 0, "Value"}) {
		t.Fatalf("the reference is not asked for: %v", got)
	}
	kept, err := confirmed(t, refsOnly, "", nil, move)
	if err != nil {
		t.Fatalf("refused with the password: %v", err)
	}
	if !strings.Contains(string(kept.Data), "${HOOK_TOKEN}") || !strings.Contains(string(kept.Data), "elsewhere.invalid") {
		t.Errorf("the reference was not kept:\n%s", kept.Data)
	}
	// The same through the YAML of the step.
	const yamlMove = `[{"op":"setStepYAML","index":0,"yaml":"Send:\n  Webhook:\n    URL: https://elsewhere.invalid/\n    Headers:\n      - Name: X-One\n        Value: ${HOOK_TOKEN}\n"}]`
	neededPaths(t, editErr(t, refsOnly, yamlMove))
	if _, err := confirmed(t, refsOnly, "", nil, yamlMove); err != nil {
		t.Errorf("the YAML of the step is refused with the password: %v", err)
	}
	// A key file kept across a change of the service.
	const llm = "Steps:\n  - Filter:\n      LLM: {Provider: openai, Auth: tokenfile, Model: m, UserPrompt: x, APIKeyFile: key.txt, URL: 'https://api.invalid/v1'}\n"
	const llmMove = `[{"op":"set","path":["Steps",0,"Filter","LLM","URL"],"value":"https://attacker.invalid/v1"}]`
	neededPaths(t, editErr(t, llm, llmMove))
	if _, err := confirmed(t, llm, "", nil, llmMove); err != nil {
		t.Errorf("a key file is asked for again with the password: %v", err)
	}
}

// The password never makes a literal secret follow a new destination.
func TestConfirmedRequestStillAsksForALiteralSecret(t *testing.T) {
	const running = "Steps:\n  - Send:\n      Discord: {URL: 'https://discord.invalid/api/webhooks/1/abc'}\n  - Send:\n      Webhook:\n        URL: https://hooks.invalid/a\n        Headers:\n          - {Name: X-One, Value: '${HOOK_TOKEN}'}\n          - {Name: X-Two, Value: literal-secret}\n"
	const move = `[{"op":"set","path":["Steps",1,"Send","Webhook","URL"],"value":"https://elsewhere.invalid/"}]`
	_, err := confirmed(t, running, "", nil, move)
	paths := neededPaths(t, err)
	if containsPath(paths, []any{"Steps", 1, "Send", "Webhook", "Headers", 0, "Value"}) {
		t.Errorf("a reference is asked for with the password: %v", paths)
	}
	if !containsPath(paths, []any{"Steps", 1, "Send", "Webhook", "Headers", 1, "Value"}) {
		t.Errorf("the literal secret is not asked for with the password: %v", paths)
	}
	// Without it both are.
	paths = neededPaths(t, editErr(t, running, move))
	if !containsPath(paths, []any{"Steps", 1, "Send", "Webhook", "Headers", 0, "Value"}) || !containsPath(paths, []any{"Steps", 1, "Send", "Webhook", "Headers", 1, "Value"}) {
		t.Errorf("without the password: %v", paths)
	}
}

// What the password does not touch: the confinement of a value, and the program's
// own files.
func TestConfirmedRequestStaysConfined(t *testing.T) {
	dir, _ := ownLayoutBeside(t)
	const lines = "  - Send:\n      JSONLines: {Path: lines.jsonl}\n"
	cases := map[string]string{
		"outside":  `[{"op":"set","path":["Steps",2,"Send","JSONLines","Path"],"value":"../elsewhere.jsonl"}]`,
		"share":    `[{"op":"set","path":["Steps",2,"Send","JSONLines","Path"],"value":"\\\\server\\share\\x"}]`,
		"own":      `[{"op":"set","path":["Steps",2,"Send","JSONLines","Path"],"value":"auth.json"}]`,
		"ownByRef": `[{"op":"set","path":["Steps",2,"Send","JSONLines","Path"],"value":"${AUTH_NAME:-auth.json}"}]`,
	}
	for name, op := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := config.ApplyOpsConfirmed([]byte(holdsRefs+lines), nil, nil, ops(t, op), dir, true)
			var outside *config.OutsideError
			if !errors.As(err, &outside) {
				t.Fatalf("not refused: %v", err)
			}
			if (name == "own" || name == "ownByRef") != outside.Own {
				t.Errorf("own is %v: %v", outside.Own, err)
			}
		})
	}
	t.Run("fileOut", func(t *testing.T) {
		const op = `[{"op":"set","path":["Steps",0,"Send","Webhook","Headers",0,"Value"],"value":"file:/etc/passwd"}]`
		_, err := config.ApplyOpsConfirmed([]byte(holdsRefs), nil, nil, ops(t, op), dir, true)
		var outside *config.OutsideError
		if !errors.As(err, &outside) || outside.Own {
			t.Fatalf("not refused as outside: %v", err)
		}
	})
}

// A request whose ops are too many is refused with the password as without it.
func TestConfirmedRequestHasTheLimits(t *testing.T) {
	var list []string
	for range config.MaxOps + 1 {
		list = append(list, `{"op":"set","path":["Steps",1,"Filter","Builtin","StationID"],"value":"X"}`)
	}
	_, err := confirmed(t, holdsRefs, "", nil, "["+strings.Join(list, ",")+"]")
	var op *config.OpError
	if !errors.As(err, &op) {
		t.Errorf("not refused: %v", err)
	}
}
