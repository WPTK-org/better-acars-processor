package test_test

import (
	"encoding/json"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// The recipes in docs/webhook-recipes.md, by their headings.
func webhookRecipes(t *testing.T) map[string]string {
	t.Helper()
	recipes := map[string]string{}
	block := regexp.MustCompile("(?s)```yaml\n(.*?)```")
	text := strings.ReplaceAll(testutil.ReadFile(t, testutil.Repo("docs/webhook-recipes.md")), "\r\n", "\n")
	for _, section := range strings.Split(text, "\n## ")[1:] {
		name, _, _ := strings.Cut(section, "\n")
		if m := block.FindStringSubmatch(section); m != nil {
			recipes[name] = m[1]
		}
	}
	return recipes
}

// Every recipe loads without a warning and sends what its service takes, for a
// message with characters that need escaping and for one with next to nothing.
func TestWebhookRecipes(t *testing.T) {
	const text = "made \"up\" <text> \\ & more\nsecond line"
	full := `{"timestamp":1750000000.25,"tail":".N00001","flight":"XX0000","label":"H1","text":` + mustJSON(t, text) + `}`
	env := map[string]string{
		"NTFY_TOPIC": "made-up-topic", "PUSHOVER_TOKEN": "made-up-token", "PUSHOVER_USER": "made-up-user",
		"INFLUX_ORG": "made-up-org", "INFLUX_BUCKET": "acars", "INFLUX_TOKEN": "made-up-token",
		"OPENSEARCH_AUTH": "bWFkZTp1cA==",
	}
	isJSON := func(t *testing.T, body string) (v map[string]any) {
		t.Helper()
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Errorf("not JSON: %v\n%s", err, body)
		}
		return v
	}
	checks := map[string]func(t *testing.T, r testutil.FakeRequest, empty bool){
		"ntfy": func(t *testing.T, r testutil.FakeRequest, empty bool) {
			want := "N00001: " + text
			if empty {
				want = "unknown aircraft: (no text)"
			}
			if r.Body != want || r.Path != "/made-up-topic" || r.Header.Get("Title") != "ACARS message" {
				t.Errorf("%s %q %q", r.Path, r.Header.Get("Title"), r.Body)
			}
		},
		"Pushover": func(t *testing.T, r testutil.FakeRequest, empty bool) {
			body := isJSON(t, r.Body)
			want := text
			if empty {
				want = "(no text)"
			}
			if body["message"] != want || body["token"] != "made-up-token" || body["user"] != "made-up-user" {
				t.Errorf("%v", body)
			}
		},
		"Loki": func(t *testing.T, r testutil.FakeRequest, empty bool) {
			var body struct {
				Streams []struct {
					Values [][]string
				}
			}
			if err := json.Unmarshal([]byte(r.Body), &body); err != nil || len(body.Streams) != 1 || len(body.Streams[0].Values) != 1 {
				t.Fatalf("%v\n%s", err, r.Body)
			}
			value := body.Streams[0].Values[0]
			want := []string{"1750000000250000000", "N00001 " + text}
			if empty {
				want = []string{"0000000", "- (no text)"} // no feeder leaves the time out
			}
			if !slices.Equal(value, want) {
				t.Errorf("%q", value)
			}
		},
		"InfluxDB": func(t *testing.T, r testutil.FakeRequest, empty bool) {
			want := `acars tail="N00001",label="H1",text="made \"up\" <text> \\ & more\nsecond line" 1750000000250`
			if empty {
				want = `acars tail="",label="",text=""`
			}
			if r.Body != want || r.Header.Get("Authorization") != "Token made-up-token" {
				t.Errorf("%q", r.Body)
			}
			if q, err := url.ParseQuery(r.Query); err != nil || q.Get("bucket") != "acars" || q.Get("org") != "made-up-org" || q.Get("precision") != "ms" {
				t.Errorf("query %q", r.Query)
			}
		},
		"OpenSearch": func(t *testing.T, r testutil.FakeRequest, empty bool) {
			body := isJSON(t, r.Body)
			want := map[string]any{"@timestamp": "2025-06-15T15:06:40Z", "tail": "N00001", "flight": "XX0000", "label": "H1", "text": text}
			if empty {
				want = map[string]any{"tail": "", "flight": "", "label": "", "text": ""}
			}
			if !maps.Equal(body, want) {
				t.Errorf("%v", body)
			}
			if r.Path != "/acars/_doc" || r.Header.Get("Authorization") != "Basic bWFkZTp1cA==" {
				t.Errorf("%s %q", r.Path, r.Header.Get("Authorization"))
			}
		},
	}
	// A source passes on only its SelectedFields, so the recipes must get what
	// they need from the example config's list.
	loadExample(t, testutil.Repo("examples/config_example.yaml"), map[string]string{
		"reference_geolocation": "35.0,-40.0",
		"acars_discord_webhook": "https://discord.com/api/webhooks/1/made-up",
	})
	selected := core.Settings.ACARSHub.ACARS.SelectedFields
	if len(selected) == 0 {
		t.Fatal("config_example.yaml selects no fields")
	}
	recipes := webhookRecipes(t)
	if len(recipes) != len(checks) {
		t.Fatalf("%d recipes, %d checks", len(recipes), len(checks))
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte("ACARSProcessorSettings: {ACARSHub: {ACARS: {Host: acars_router}}}\n"+recipes[name]), 0o600); err != nil {
				t.Fatal(err)
			}
			loadExample(t, path, env)
			webhook := config.Active.Steps[0].Send.Webhook
			f := testutil.NewFakeServer(t)
			address, err := url.Parse(webhook.URL)
			if err != nil {
				t.Fatal(err)
			}
			fake, err := url.Parse(f.URL)
			if err != nil {
				t.Fatal(err)
			}
			address.Scheme, address.Host = fake.Scheme, fake.Host
			webhook.URL = address.String()
			for i, message := range []string{full, `{}`} {
				m := testutil.DecodeACARS(t, message).Prepare()
				core.SelectFields(m, selected)
				if _, err := webhook.Send(core.NewStore(), core.Delivery{Message: m}); err != nil {
					t.Fatal(err)
				}
				requests := f.All()
				r := requests[len(requests)-1]
				if strings.Contains(r.Body, "<no value>") {
					t.Errorf("%s", r.Body)
				}
				check(t, r, i == 1)
			}
		})
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
