package config_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// A secret that is part text and part reference is hidden like any other, with
// what the reference stands for; one that is only a reference is shown.
func TestSecretWithAReferenceInItIsHidden(t *testing.T) {
	t.Setenv("BAP_TEST_HOST", "variable-host.invalid")
	t.Setenv("BAP_TEST_SITE", "variable-site")
	const running = `ACARSProcessorSettings:
  Database:
    Enabled: true
    Type: mariadb
    ConnectionString: "user:literal-one@tcp(${BAP_TEST_HOST}:3306)/acars"
Steps:
  - Send:
      Webhook:
        URL: "https://hooks.invalid/x?token=literal-two&site=${BAP_TEST_SITE}"
        Headers:
          - {Name: A, Value: "${BAP_TEST_SITE:-literal-three}"}
          - {Name: B, Value: "literal-four$${x}"}
          - {Name: C, Value: "${BAP_TEST_SITE}"}
  - Send:
      Discord: {URL: "https://${BAP_TEST_HOST}/literal-five"}
`
	view := config.View([]byte(running), t.TempDir())
	all, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"literal-", "variable-"} {
		if strings.Contains(string(all), secret) {
			t.Errorf("the page is shown %q: %s", secret, all)
		}
	}
	// Where a literal host points is told, one from a variable is not.
	const reference = "${BAP_TEST_SITE}"
	for _, shown := range []any{view.File, view.Effective} {
		text, err := json.Marshal(shown)
		if err != nil {
			t.Fatal(err)
		}
		for want, times := range map[string]int{`"host":"https://hooks.invalid"`: 1, `"host":`: 1, `"Value":"` + reference + `"`: 1} {
			if got := strings.Count(string(text), want); got != times {
				t.Errorf("%s is there %d times, not %d: %s", want, got, times, text)
			}
		}
	}

	// A step saved as it was shown, with a line more, keeps all of them.
	zero := 0
	got, err := config.ApplyOps([]byte(running), nil, nil, []config.Op{{Op: "setStepYAML", Index: &zero, YAML: view.Steps[0] + "        Method: PUT\n"}}, t.TempDir())
	if err != nil {
		t.Fatalf("%v\n%s", err, view.Steps[0])
	}
	for _, kept := range []string{"token=literal-two&site=${BAP_TEST_SITE}", "${BAP_TEST_SITE:-literal-three}", "literal-four$${x}", "Method: PUT"} {
		if !strings.Contains(string(got.Data), kept) {
			t.Errorf("the draft lacks %q:\n%s", kept, got.Data)
		}
	}

	// It is entered again when it would go elsewhere, as every secret is.
	_, err = config.ApplyOps([]byte(running), nil, nil, []config.Op{{Op: "set", Path: []any{"Steps", 0, "Send", "Webhook", "URL"}, Value: "https://other.invalid/"}}, t.TempDir())
	if err == nil {
		t.Fatal("the headers go to another host")
	}
	for _, path := range []string{"Headers[0].Value", "Headers[1].Value", "Headers[2].Value"} {
		if !strings.Contains(err.Error(), path) {
			t.Errorf("%s is not asked for again: %v", path, err)
		}
	}
}
