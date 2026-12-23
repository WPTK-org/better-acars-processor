package web

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// The step form draws a group of a language model block (Azure settings, AWS settings ...) only when it applies to the
// chosen Provider and Sign in with, or when something in it is set. The table of which group applies to what is held once,
// in labels.json (llm.groups). These tests hold it to the program's own check of these blocks (core.LLMEndpoint's
// EndpointInfo), so that a rule the program changes cannot leave the page hiding a group the program asks for.

type groupRule struct {
	Provider []string `json:"provider"`
	Auth     []string `json:"auth"`
}

func llmGroupRules(t *testing.T) map[string]groupRule {
	t.Helper()
	var l struct {
		LLM struct {
			Groups map[string]groupRule `json:"groups"`
		} `json:"llm"`
	}
	if err := json.Unmarshal([]byte(read(t, "assets/labels.json")), &l); err != nil {
		t.Fatal(err)
	}
	return l.LLM.Groups
}

func (r groupRule) applies(provider, auth string) bool {
	return slices.Contains(r.Provider, provider) || slices.Contains(r.Auth, auth)
}

func enumOf(t *testing.T, def, key string) []string {
	t.Helper()
	var out []string
	for _, v := range loadSchema(t).Defs[def].Properties[key].Enum {
		out = append(out, toString(v))
	}
	return out
}

func problemsOf(e core.LLMEndpoint) []string {
	var out []string
	for _, err := range e.EndpointInfo("LLM").Problems {
		out = append(out, err.Error())
	}
	return out
}

func baseEndpoint(provider, auth string) core.LLMEndpoint {
	return core.LLMEndpoint{Provider: provider, Auth: auth, Model: "made-up-model", UserPrompt: "Is this made up?", URL: "http://127.0.0.1:1/v1", MessageTextLeavesThisMachine: true}
}

func TestLLMGroupRulesNameValuesTheProgramHas(t *testing.T) {
	rules := llmGroupRules(t)
	for _, def := range []string{"LLMFilter", "LLMAnnotator"} {
		providers, auths := enumOf(t, def, "Provider"), enumOf(t, def, "Auth")
		for group, r := range rules {
			for _, p := range r.Provider {
				if !slices.Contains(providers, p) {
					t.Errorf("llm.groups.%s names Provider %q, which %s does not take", group, p, def)
				}
			}
			for _, a := range r.Auth {
				if !slices.Contains(auths, a) {
					t.Errorf("llm.groups.%s names Auth %q, which %s does not take", group, a, def)
				}
			}
		}
	}
}

// The program refuses the Azure settings, and the AWS settings, with any Provider but their own: the table names exactly
// that Provider.
func TestLLMGroupRulesAgreeWithTheProvidersTheProgramAllows(t *testing.T) {
	rules := llmGroupRules(t)
	cases := []struct {
		group, refusal string
		set            func(*core.LLMEndpoint)
	}{
		{"Azure", "the Azure settings need Provider: azure", func(e *core.LLMEndpoint) { e.Azure.Cloud = "public" }},
		{"AWS", "AWS is for Provider: bedrock", func(e *core.LLMEndpoint) { e.AWS.Region = "us-east-1" }},
	}
	for _, c := range cases {
		for _, provider := range append([]string{""}, enumOf(t, "LLMFilter", "Provider")...) {
			e := baseEndpoint(provider, "")
			c.set(&e)
			refused := slices.ContainsFunc(problemsOf(e), func(p string) bool { return strings.Contains(p, c.refusal) })
			if drawn := slices.Contains(rules[c.group].Provider, provider); drawn == refused {
				t.Errorf("Provider %q with the %s settings: the program refuses them = %v, but llm.groups.%s draws the group for it = %v", provider, c.group, refused, c.group, drawn)
			}
		}
	}
}

// Whatever group the program asks a setting of, for a Provider and a Sign in with, the form draws that group for them.
func TestLLMGroupRulesCoverEveryGroupTheProgramAsksFor(t *testing.T) {
	rules := llmGroupRules(t)
	mention := regexp.MustCompile(`\b(Anthropic|OpenAI|Azure|Google|AWS|SignIn)(\.|:|'| settings| credentials| project)`)
	for _, provider := range append([]string{""}, enumOf(t, "LLMFilter", "Provider")...) {
		for _, auth := range enumOf(t, "LLMFilter", "Auth") {
			// With and without an address: a check of the sign-in runs only once the endpoint is complete, and a
			// Provider that has its own address needs none.
			bare := baseEndpoint(provider, auth)
			bare.URL = ""
			for _, problem := range append(problemsOf(baseEndpoint(provider, auth)), problemsOf(bare)...) {
				for _, m := range mention.FindAllStringSubmatch(problem, -1) {
					r, ok := rules[m[1]]
					if !ok {
						t.Errorf("the program names the group %q (%q), and llm.groups has no rule for it: add one", m[1], problem)
					} else if !r.applies(provider, auth) {
						t.Errorf("Provider %q with Auth %q: the program asks for %s (%q), and llm.groups.%s does not draw it: add the Provider or the Auth", provider, auth, m[1], problem, m[1])
					}
				}
			}
		}
	}
}
