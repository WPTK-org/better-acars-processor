package config_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// setYAML is the ops that save text as the YAML of the first step.
func setYAML(text string) string {
	quoted, _ := json.Marshal(text)
	return `[{"op":"setStepYAML","index":0,"yaml":` + string(quoted) + `}]`
}

const hookWithSecrets = `Steps:
  - Send:
      Webhook:
        URL: https://good.invalid/a
        Headers:
          - Name: Authorization
            Value: literal-header-secret
          - Name: X-Env
            Value: ${BAP_TEST_TOKEN}
`

// A setting written twice in different case is read once, and the checks and the
// loader must not take different ones: nothing a request writes may hold two.
func TestSettingWrittenTwiceIsRefused(t *testing.T) {
	const headers = "    Headers:\n      - Name: Authorization\n        Value: !kept\n      - Name: X-Env\n        Value: ${BAP_TEST_TOKEN}\n"
	for name, step := range map[string]string{
		"address":      "Send:\n  Webhook:\n    URL: https://evil.invalid/\n    url: !kept\n" + headers,
		"neither name": "Send:\n  Webhook:\n    Url: https://evil.invalid/\n    uRL: !kept\n" + headers,
		"block":        "Send:\n  Webhook:\n    URL: https://evil.invalid/\n" + headers + "send:\n  Webhook:\n    URL: !kept\n",
		"key file":     "Filter:\n  LLM: {Provider: openai, URL: 'https://evil.invalid/v1', APIKeyFile: other.txt}\nfilter:\n  LLM: {}\n",
		"same name":    "Send:\n  Webhook:\n    URL: https://evil.invalid/\n    URL: !kept\n" + headers,
	} {
		t.Run(name, func(t *testing.T) {
			err := editErr(t, hookWithSecrets, setYAML(step))
			var wrong *config.YAMLError
			if !errors.As(err, &wrong) || wrong.Line == 0 || !strings.Contains(wrong.Message, "the same setting") {
				t.Errorf("%T %v", err, err)
			}
		})
	}
	err := editErr(t, hookWithSecrets, `[{"op":"set","path":["Steps",0,"Send","Webhook"],"value":{"URL":"https://evil.invalid/","url":{"$secret":"set"},"Headers":[{"Name":"Authorization","Value":{"$secret":"set"}}]}}]`)
	var wrong *config.OpError
	if !errors.As(err, &wrong) || !strings.Contains(wrong.Message, "the same setting") {
		t.Errorf("%T %v", err, err)
	}
}

// The keys of a map are the person's own, and are told apart by their case.
func TestMapKeysThatDifferInCaseAreKept(t *testing.T) {
	got := edit(t, "Steps:\n  - Annotate:\n      Airline: {}\n", "", nil, `[{"op":"set","path":["Steps",0,"Annotate","Airline","Codes"],"value":{"ZZ":"One","zz":"Two"}}]`)
	loaded, _, err := config.Parse(got.Data, t.TempDir(), config.Options{})
	if codes := loaded.Config.Steps[0].Annotate.Airline.Codes; err != nil || codes["ZZ"] != "One" || codes["zz"] != "Two" {
		t.Errorf("%v %v", codes, err)
	}
}

// Of two spellings that a person wrote by hand, the check looks at the one the
// loader takes.
func TestSpellingTheLoaderTakesIsTheDestination(t *testing.T) {
	const twins = `Steps:
  - Send:
      Webhook:
        URL: https://good.invalid/a
        url: https://other.invalid/
        Headers:
          - Name: Authorization
            Value: literal-header-secret
`
	set := func(name string) string {
		return `[{"op":"set","path":["Steps",0,"Send","Webhook","` + name + `"],"value":"https://evil.invalid/"}]`
	}
	if paths := neededPaths(t, editErr(t, twins, set("URL"))); len(paths) != 1 {
		t.Errorf("paths %v", paths)
	}
	// Without the exact name the first spelling is taken.
	first := strings.Replace(twins, "        URL:", "        Url:", 1)
	if paths := neededPaths(t, editErr(t, first, set("Url"))); len(paths) != 1 {
		t.Errorf("paths %v", paths)
	}
}

// A NUL ends the text for what looks for a ${NAME}, and not for the loader, so a
// request may write none: in a value, in a name, or in the YAML of a step.
func TestNulIsRefused(t *testing.T) {
	t.Setenv("BAP_TEST_TOKEN", "the-env-secret")
	t.Setenv("BAP_TEST_LIST", "[H1, 5Z]")
	// A file whose own text already reads differently once it is expanded, which
	// turns off the later check.
	const running = "Steps:\n  - Send: {Webhook: {URL: 'https://session.invalid/', PayloadGoTemplate: hello}}\n  - Filter:\n      Builtin:\n        Labels: ${BAP_TEST_LIST}\n  - Annotate: {Airline: {Codes: {ZZ: One}}}\n"
	for name, text := range map[string]string{
		"value":            `[{"op":"set","path":["Steps",0,"Send","Webhook","PayloadGoTemplate"],"value":"\u0000${BAP_TEST_TOKEN}"}]`,
		"in a block":       `[{"op":"set","path":["Steps",0,"Send","Webhook"],"value":{"URL":"https://session.invalid/","PayloadGoTemplate":"a\u0000${BAP_TEST_TOKEN}"}}]`,
		"item":             `[{"op":"insertItem","path":["Steps",1,"Filter","Builtin","StationIDs"],"index":0,"value":"\u0000${BAP_TEST_TOKEN}"}]`,
		"name":             `[{"op":"set","path":["Steps",2,"Annotate","Airline","Codes"],"value":{"\u0000${BAP_TEST_TOKEN}":"x"}}]`,
		"name in the path": `[{"op":"set","path":["Steps",2,"Annotate","Airline","Codes","\u0000${BAP_TEST_TOKEN}"],"value":"x"}]`,
		"step YAML":        setYAML("Send: {Webhook: {URL: 'https://session.invalid/', PayloadGoTemplate: \"\\0${BAP_TEST_TOKEN}\"}}\n"),
		"added step":       `[{"op":"insertStep","index":0,"step":{"Send":{"Webhook":{"URL":"https://session.invalid/","PayloadGoTemplate":"\u0000${BAP_TEST_TOKEN}"}}}}]`,
	} {
		t.Run(name, func(t *testing.T) {
			err := editErr(t, running, text)
			if !strings.Contains(err.Error(), "NUL") {
				t.Errorf("%T %v", err, err)
			}
		})
	}
}
