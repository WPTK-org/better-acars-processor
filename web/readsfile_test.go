package web

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

const askHint = "Changing this asks for your password."

// readsFileNames are the settings tagged readsfile:"true", found by walking the config's types.
func readsFileNames(t reflect.Type, seen map[reflect.Type]bool, out map[string]bool) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || seen[t] {
		return
	}
	seen[t] = true
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Tag.Get("readsfile") == "true" {
			out[f.Name] = true
		}
		readsFileNames(f.Type, seen, out)
	}
}

// Changing a setting tagged readsfile:"true" asks for the account password, so its hint says so; and no other
// hint says it. A new tagged setting without the sentence fails here.
func TestHintsTellWhatAsksForThePassword(t *testing.T) {
	tagged := map[string]bool{}
	readsFileNames(reflect.TypeOf(config.Config{}), map[reflect.Type]bool{}, tagged)
	if len(tagged) == 0 {
		t.Fatal("no setting is tagged readsfile; the walk of the config's types found none")
	}
	var l struct {
		Hints map[string]string `json:"hints"`
	}
	if err := json.Unmarshal([]byte(read(t, "assets/labels.json")), &l); err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for key, hint := range l.Hints {
		name := key[strings.LastIndex(key, ".")+1:]
		says := strings.Contains(hint, askHint)
		switch {
		case tagged[name] && !says:
			t.Errorf("hint %s: the setting reads a file and changing it asks for the password, so the hint ends with %q", key, askHint)
		case !tagged[name] && says:
			t.Errorf("hint %s says it asks for the password, and the setting is not tagged readsfile", key)
		}
		if tagged[name] {
			found[name] = true
		}
	}
	for name := range tagged {
		if !found[name] {
			t.Errorf("no hint in labels.json for the setting %s, which reads a file", name)
		}
	}
}
