package core

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// secretStrings are the settings of an LLMEndpoint, nested blocks too, that the
// config tags as secrets.
func secretStrings(v reflect.Value, name string, out map[string]reflect.Value) {
	for i := range v.NumField() {
		field := v.Type().Field(i)
		if !field.IsExported() {
			continue
		}
		switch f := v.Field(i); {
		case f.Kind() == reflect.Struct:
			secretStrings(f, name+field.Name+".", out)
		case f.Kind() == reflect.String && field.Tag.Get("secret") == "true":
			out[name+field.Name] = f
		}
	}
}

// A message about a language model's settings names the setting and not its
// value, whatever the Provider and Auth and however wrong the value is: the draft
// check is shown to a session that must not read a stored key.
func TestLLMProblemsNameTheSettingNotItsValue(t *testing.T) {
	var fields map[string]reflect.Value
	{
		fields = map[string]reflect.Value{}
		var e LLMEndpoint
		secretStrings(reflect.ValueOf(&e).Elem(), "", fields)
	}
	if len(fields) < 6 {
		t.Fatalf("only %d secret settings: %v", len(fields), fields)
	}
	markers := []string{"LEAK-with a space", "LEAK-new\nline", "LEAK-no-scheme", "://LEAK:bad@[host", "LEAK-%s\"q\"\\"}
	tried := 0
	for provider := range llmProviders {
		for auth := range llmAuthMethods {
			for name := range fields {
				for _, marker := range markers {
					var e LLMEndpoint
					e.Provider, e.Auth, e.Model, e.UserPrompt = provider, auth, "m", "x"
					all := map[string]reflect.Value{}
					secretStrings(reflect.ValueOf(&e).Elem(), "", all)
					for _, v := range all {
						v.SetString("fine-value")
					}
					all[name].SetString(marker)
					var problems []error
					for _, shape := range []string{"", "https://api.invalid/v1"} {
						e.URL = shape
						if name == "URL" {
							e.URL = marker
						}
						problems = append(problems, e.EndpointInfo("LLM").Problems...)
					}
					tried++
					if text := errors.Join(problems...); text != nil && strings.Contains(text.Error(), "LEAK") {
						t.Fatalf("Provider %q, Auth %q, %s = %q: a message holds the value:\n%s", provider, auth, name, marker, text)
					}
				}
			}
		}
	}
	t.Logf("%d combinations", tried)
}
