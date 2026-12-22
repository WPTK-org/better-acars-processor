package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A public receiver needs an explicit yes while nothing can redact for it.
func TestPublicReceiverNeedsAllowUnredactedPublic(t *testing.T) {
	for receiver, block := range map[string]string{
		"Discord":   `URL: http://example.invalid`,
		"Bluesky":   `Identifier: made-up.example, AppPassword: made-up`,
		"Matrix":    `Homeserver: http://example.invalid, AccessToken: made-up, RoomID: "!a:b"`,
		"Telegram":  `BotToken: "1:made-up", ChatID: "1"`,
		"MQTT":      `Broker: "mqtt://example.invalid:1883"`,
		"Apprise":   `URL: http://example.invalid`,
		"Webhook":   `URL: http://example.invalid`,
		"Mastodon":  `Server: http://example.invalid, AccessToken: made-up`,
		"NewRelic":  `APIKey: made-up`,
		"JSONLines": `Path: made-up.jsonl`,
		"Forward":   `Address: "example.invalid:5550"`,
	} {
		for extra, ok := range map[string]bool{
			"Public: true": false,
			"Public: true, AllowUnredactedPublic: true": true,
			"Public: false": true,
		} {
			useConfig(t, Config{})
			old := configFilePath
			t.Cleanup(func() { configFilePath = old })
			configFilePath = filepath.Join(t.TempDir(), "config.yaml")
			yaml := "Steps:\n  - Send:\n      " + receiver + ": {" + block + ", " + extra + "}\n"
			if err := os.WriteFile(configFilePath, []byte(yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			warnings, err := LoadConfig()
			if (err == nil) != ok {
				t.Errorf("%s with %s: %v", receiver, extra, err)
			}
			if !ok && err != nil && !strings.Contains(err.Error(), "AllowUnredactedPublic") {
				t.Errorf("%s: the error does not say what to set: %v", receiver, err)
			}
			if strings.Contains(strings.Join(warnings, "\n"), "not a setting") {
				t.Errorf("%s: %s: %v", receiver, extra, warnings)
			}
		}
	}
}
