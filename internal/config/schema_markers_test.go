package config_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// schemaAt is the schema at a path of property names, "[]" for the item of a
// list, through the definitions.
func schemaAt(t *testing.T, root map[string]any, path ...string) map[string]any {
	t.Helper()
	defs, _ := root["$defs"].(map[string]any)
	resolve := func(s map[string]any) map[string]any {
		for {
			ref, ok := s["$ref"].(string)
			if !ok {
				return s
			}
			s, _ = defs[strings.TrimPrefix(ref, "#/$defs/")].(map[string]any)
		}
	}
	s := resolve(root)
	for _, name := range path {
		if name == "[]" {
			s, _ = s["items"].(map[string]any)
		} else {
			properties, _ := resolve(s)["properties"].(map[string]any)
			s, _ = properties[name].(map[string]any)
		}
		if s == nil {
			t.Fatalf("the schema has nothing at %v", path)
		}
		s = resolve(s)
	}
	return s
}

func TestSchemaMarkers(t *testing.T) {
	var root map[string]any
	if err := json.Unmarshal([]byte(testutil.ReadFile(t, testutil.Repo("schema.json"))), &root); err != nil {
		t.Fatal(err)
	}
	// An editor allows what the documents say to write: an anchor under a top-level x- key.
	top := schemaAt(t, root)
	if allowed, _ := top["patternProperties"].(map[string]any); len(allowed) != 1 || allowed["^x-"] != true || top["additionalProperties"] != false {
		t.Errorf("the schema allows %v at the top level, and any other key: %v", allowed, top["additionalProperties"])
	}
	send := []string{"Steps", "[]", "Send"}
	at := func(path ...string) map[string]any { return schemaAt(t, root, path...) }
	for name, path := range map[string][]string{
		"Webhook URL":               append(slices.Clone(send), "Webhook", "URL"),
		"Webhook header value":      append(slices.Clone(send), "Webhook", "Headers", "[]", "Value"),
		"Apprise URLs item":         append(slices.Clone(send), "Apprise", "URLs", "[]"),
		"Discord URL":               append(slices.Clone(send), "Discord", "URL"),
		"ADS-B provider API key":    {"Steps", "[]", "Annotate", "ADSBProviders", "Providers", "[]", "APIKey"},
		"LLM filter API key":        {"Steps", "[]", "Filter", "LLM", "APIKey"},
		"Redact salt":               {"Steps", "[]", "Redact", "Salt"},
		"Database ConnectionString": {"ACARSProcessorSettings", "Database", "ConnectionString"},
		"Digest Discord URL":        {"Digest", "Send", "Discord", "URL"},
	} {
		if at(path...)["x-secret"] != true {
			t.Errorf("%s is not marked x-secret", name)
		}
	}
	for name, path := range map[string][]string{
		"Webhook Method":      append(slices.Clone(send), "Webhook", "Method"),
		"Webhook header name": append(slices.Clone(send), "Webhook", "Headers", "[]", "Name"),
		"Apprise URLs list":   append(slices.Clone(send), "Apprise", "URLs"),
		"Database type":       {"ACARSProcessorSettings", "Database", "Type"},
	} {
		if _, marked := at(path...)["x-secret"]; marked {
			t.Errorf("%s is marked x-secret", name)
		}
	}
	for name, path := range map[string][]string{
		"SQLiteDatabasePath":   {"ACARSProcessorSettings", "Database", "SQLiteDatabasePath"},
		"PublicKillSwitchFile": {"ACARSProcessorSettings", "PublicKillSwitchFile"},
		"JSONLines Path":       append(slices.Clone(send), "JSONLines", "Path"),
		"Watchlist Path":       {"Steps", "[]", "Annotate", "Watchlist", "Path"},
		"Watchlist CacheFile":  {"Steps", "[]", "Annotate", "Watchlist", "CacheFile"},
		"FAA File":             {"Steps", "[]", "Annotate", "FAA", "File"},
		"GroundStation File":   {"Steps", "[]", "Annotate", "GroundStation", "File"},
	} {
		if at(path...)["x-path"] != true {
			t.Errorf("%s is not marked x-path", name)
		}
	}
	// What a step takes is the blocks of the program, in their order.
	for name, want := range map[string][]string{
		"Filter":   {"Builtin", "Geofence", "LLM", "Cooldown"},
		"Annotate": {"ADSB", "Tar1090", "ADSBProviders", "Airline", "ADSBdb", "Airframes", "AircraftDB", "FAA", "Airports", "Weather", "GroundStation", "Label", "Watchlist", "LLM"},
		"Send":     {"Apprise", "Bluesky", "Discord", "Forward", "JSONLines", "Matrix", "MQTT", "NewRelic", "Telegram", "Webhook", "Mastodon"},
	} {
		step := at("Steps", "[]", name)
		var got []string
		list, _ := step["x-modules"].([]any)
		for _, block := range list {
			got = append(got, block.(string))
			if _, ok := step["properties"].(map[string]any)[block.(string)]; !ok {
				t.Errorf("%s: x-modules names %s, which is not a property", name, block)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s x-modules = %v", name, got)
		}
	}
	if at("Steps", "[]", "Redact")["x-options-only"] != true {
		t.Errorf("Redact is not marked x-options-only")
	}
	for name, path := range map[string][]string{
		"FromTower":          {"Steps", "[]", "Filter", "Builtin", "FromTower"},
		"HTTPServer.Address": {"ACARSProcessorSettings", "HTTPServer", "Address"},
		"ProfilingPort":      {"ACARSProcessorSettings", "ProfilingPort"},
	} {
		if at(path...)["x-deprecated"] != true {
			t.Errorf("%s is not marked x-deprecated", name)
		}
	}
	if _, marked := at("Steps", "[]", "Filter", "Builtin", "FromGroundStation")["x-deprecated"]; marked {
		t.Errorf("FromGroundStation is marked x-deprecated")
	}
}
