package config_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// webhookViews is the webhook address of the first step's Send in a made-up config, as the file view and the effective view
// hold it, and as the YAML of a step.
func webhookViews(t *testing.T, address string) (file, effective any, whole string) {
	t.Helper()
	data := []byte("Steps:\n  - Send:\n      Webhook:\n        URL: " + address + "\n")
	view := config.View(data, t.TempDir())
	url := func(root any) any {
		for _, key := range []string{"Steps", "", "Send", "Webhook", "URL"} {
			switch v := root.(type) {
			case map[string]any:
				root = v[key]
			case []any:
				root = v[0]
			default:
				return nil
			}
		}
		return root
	}
	return url(view.File), url(view.Effective), everything(t, view)
}

// A stored address says where it points, and no part of it that could be the secret: the user, the password, the path, the
// query and the fragment of a made-up address are in no part of a view.
func TestStoredAddressShowsOnlyItsHost(t *testing.T) {
	secrets := []string{"canary-user", "canary-pass", "canary-path", "canary-query", "canary-fragment"}
	// An '@' after the end of the authority is not a user part: no host is shown, since the text before it is secret.
	for name, address := range map[string]string{
		"an at in the path":     "https://canary-user:1234/canary-path@hooks.example.test/x",
		"an at in the fragment": "https://canary-user:5678#canary-fragment@hooks.example.test",
		"an at in the query":    "https://canary-user:9012?canary-query@hooks.example.test",
		// The password may hold an @ and a slash: what looks like the host is part of it.
		"an at after a user": "https://canary-user:3456@corp.example/x@b.example",
	} {
		t.Run(name, func(t *testing.T) {
			file, effective, whole := webhookViews(t, "'"+address+"'")
			for _, secret := range append(secrets, "1234", "5678", "9012", "3456", "corp.example", "b.example") {
				if strings.Contains(whole, secret) {
					t.Errorf("a view holds %s: %s", secret, whole)
				}
			}
			for view, got := range map[string]any{"file": file, "effective": effective} {
				if m, ok := got.(map[string]any); ok {
					if _, has := m["host"]; has {
						t.Errorf("%s view has a host: %v", view, m)
					}
				}
			}
		})
	}
	for name, tc := range map[string]struct{ address, host string }{
		"every part":       {"https://canary-user:canary-pass@hooks.example.test/canary-path/x?k=canary-query#canary-fragment", "https://hooks.example.test"},
		"a port":           {"http://hooks.example.test:8443/canary-path?k=canary-query", "http://hooks.example.test:8443"},
		"a name only":      {"https://canary-user@hooks.example.test/canary-path", "https://hooks.example.test"},
		"a query only":     {"https://hooks.example.test?k=canary-query", "https://hooks.example.test"},
		"a fragment only":  {"https://hooks.example.test#canary-fragment", "https://hooks.example.test"},
		"an upper scheme":  {"HTTPS://hooks.example.test/canary-path", "https://hooks.example.test"},
		"an address in v6": {"http://canary-user:canary-pass@[2001:db8::1]:8080/canary-path", "http://[2001:db8::1]:8080"},
	} {
		t.Run(name, func(t *testing.T) {
			file, effective, whole := webhookViews(t, "'"+tc.address+"'")
			for _, secret := range secrets {
				if strings.Contains(whole, secret) {
					t.Errorf("a view holds %s: %s", secret, whole)
				}
			}
			want := map[string]any{"$secret": "set", "host": tc.host}
			for view, got := range map[string]any{"file": file, "effective": effective} {
				out, _ := json.Marshal(got)
				wanted, _ := json.Marshal(want)
				if string(out) != string(wanted) {
					t.Errorf("%s view: %s, want %s", view, out, wanted)
				}
			}
		})
	}
}

// No host for a value that is a reference, names a file or is not an http or https address.
func TestStoredValueWithNoAddressHasNoHost(t *testing.T) {
	t.Setenv("BAP_TEST_HOOK", "https://hooks.example.test/canary-path")
	for name, address := range map[string]string{
		"a reference":    "${BAP_TEST_HOOK}",
		"a file":         "file:hook.txt",
		"another scheme": "ftp://hooks.example.test/canary-path",
		"no scheme":      "hooks.example.test/canary-path",
		"a plain secret": "canary-pass",
		"an empty host":  "https:///canary-path",
		"not an address": "https://[canary-path",
	} {
		t.Run(name, func(t *testing.T) {
			file, effective, whole := webhookViews(t, "'"+address+"'")
			if strings.Contains(whole, "canary-path") || strings.Contains(whole, "canary-pass") {
				t.Errorf("a view holds the secret: %s", whole)
			}
			for view, got := range map[string]any{"file": file, "effective": effective} {
				if m, ok := got.(map[string]any); ok {
					if _, has := m["host"]; has {
						t.Errorf("%s view has a host: %v", view, m)
					}
				}
			}
		})
	}
}

// An address that came from a variable the file's text cannot be matched to has no host either.
func TestAddressFromAVariableHasNoHost(t *testing.T) {
	const address = "https://hooks.example.test/canary-path"
	for name, tc := range map[string]struct{ value, text string }{
		// The file has no URL: the variable brings one along.
		"a setting": {"POST\n        URL: " + address, "Steps:\n  - Send:\n      Webhook:\n        Method: ${BAP_TEST_HOOK}\n"},
		// The variable brings a step, which takes the place of the file's second one.
		"a step": {
			"TEST-1\n  - Send:\n      Webhook:\n        URL: " + address,
			"Steps:\n  - Filter:\n      Builtin:\n        StationID: ${BAP_TEST_HOOK}\n  - Send:\n      Webhook:\n        URL: https://typed.example.test/x\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("BAP_TEST_HOOK", tc.value)
			body := everything(t, config.View([]byte(tc.text), t.TempDir()))
			if strings.Contains(body, "hooks.example.test") || strings.Contains(body, "canary-path") {
				t.Errorf("a view holds what a variable brought in: %s", body)
			}
			// It says that an address is set, or the case is none.
			if !strings.Contains(body, `"URL":{"$secret":"set"}`) {
				t.Errorf("no address in the view: %s", body)
			}
		})
	}
}

// Only a setting that names where something is sent shows a host: a secret that happens to be written as an address shows none.
func TestSecretThatIsNotAnAddressHasNoHost(t *testing.T) {
	data := []byte("Steps:\n  - Send:\n      Telegram:\n        BotToken: 'https://canary-token.example.app/canary-path'\n")
	view := config.View(data, t.TempDir())
	if body := everything(t, view); strings.Contains(body, "canary-token") || strings.Contains(body, "example.app") || strings.Contains(body, "canary-path") {
		t.Errorf("a view holds the secret or its host: %s", body)
	}
}
