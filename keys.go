package main

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	// Keys that still work under their old name.
	renamedKeys = map[string]string{
		"AboveSignaldBm": "AboveSignaldB",
		"BelowSignaldBm": "BelowSignaldB",
	}
	// Keys an older release had.
	removedKeys = map[string]string{
		"Ollama": "v2.0.0",
		"OpenAI": "v2.0.0",
	}
)

// keyCheck compares the keys of a config with the settings there are.
type keyCheck struct {
	warnings []string
	// Set when a key was renamed in the tree so that decoding skips it.
	changed bool
}

// checkKeys warns about every key in config that is not exactly the name of a
// setting. The decoder matches names whatever their case, so a key that differs
// from another only in case is renamed here: the exact one is used. The config
// to decode is returned.
func checkKeys(config []byte) (decode []byte, warnings []string) {
	var document yaml.Node
	// The decoder reports a config that cannot be parsed.
	if yaml.Unmarshal(config, &document) != nil || len(document.Content) == 0 {
		return config, nil
	}
	c := keyCheck{}
	c.walk(document.Content[0], reflect.TypeFor[Config](), "", 0)
	if !c.changed {
		return config, c.warnings
	}
	keepPlainScalars(&document)
	out, err := yaml.Marshal(&document)
	if err != nil {
		return config, c.warnings
	}
	return out, c.warnings
}

// keepPlainScalars stops the encoder from quoting values such as yes, which the
// decoder reads as a boolean only while they are unquoted.
func keepPlainScalars(n *yaml.Node) {
	if n.Kind == yaml.ScalarNode && n.Style == 0 {
		n.Tag = ""
	}
	for _, child := range n.Content {
		keepPlainScalars(child)
	}
}

// settings lists the keys a struct type takes, with their types.
func settings(t reflect.Type) map[string]reflect.Type {
	found := map[string]reflect.Type{}
	for i := range t.NumField() {
		field := t.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		switch {
		case name == "-" || field.Type.Kind() == reflect.Interface || !field.IsExported():
		case field.Anonymous && name == "" && field.Type.Kind() == reflect.Struct:
			for key, keyType := range settings(field.Type) {
				found[key] = keyType
			}
		case name == "":
			found[field.Name] = field.Type
		default:
			found[name] = field.Type
		}
	}
	return found
}

func (c *keyCheck) walk(n *yaml.Node, t reflect.Type, path string, depth int) {
	// An anchor can hold itself.
	if depth > 30 {
		return
	}
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case t.Kind() == reflect.Slice && n.Kind == yaml.SequenceNode:
		for i, item := range n.Content {
			c.walk(item, t.Elem(), fmt.Sprintf("%s[%d]", path, i), depth+1)
		}
	case t.Kind() == reflect.Struct && n.Kind == yaml.MappingNode:
		c.walkMapping(n, t, path, depth)
	}
}

func (c *keyCheck) walkMapping(n *yaml.Node, t reflect.Type, path string, depth int) {
	known := settings(t)
	exact := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		exact[n.Content[i].Value] = true
	}
	used := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		// <<: *anchor, or a list of them.
		if key.Value == "<<" {
			merged := []*yaml.Node{value}
			if value.Kind == yaml.SequenceNode {
				merged = value.Content
			}
			for _, m := range merged {
				c.walk(m, t, path, depth+1)
			}
			continue
		}
		name := key.Value
		full := name
		if path != "" {
			full = path + "." + name
		}
		warn := func(format string, args ...any) {
			c.warnings = append(c.warnings, fmt.Sprintf("line %d: %s ", key.Line, full)+fmt.Sprintf(format, args...))
		}
		if _, ok := known[name]; !ok {
			canonical := ""
			for setting := range known {
				if strings.EqualFold(setting, name) {
					canonical = setting
				}
			}
			switch {
			case canonical == "":
				if release, removed := removedKeys[name]; removed {
					warn("was removed in %s and is ignored", release)
				} else {
					warn("is not a setting and is ignored")
				}
				continue
			case exact[canonical] || used[canonical]:
				warn("is ignored because %s is also set", canonical)
				key.Value = "ignored " + name
				c.changed = true
				continue
			default:
				warn("should be written %s: it is used for now, a later release rejects it", canonical)
				name = canonical
			}
		}
		used[name] = true
		if newName, ok := renamedKeys[name]; ok {
			warn("is now called %s: the old name stops working in a later release", newName)
		}
		c.walk(value, known[name], strings.TrimSuffix(full, key.Value)+name, depth+1)
	}
}

// stepWarnings reports a config that loads but cannot do anything useful.
func stepWarnings(c Config) (warnings []string) {
	sends := false
	for i, step := range c.Steps {
		filters := !reflect.DeepEqual(step.Filter, EmptyFilter)
		annotates := !reflect.DeepEqual(step.Annotate, EmptyAnnotator)
		stepSends := !reflect.DeepEqual(step.Send, EmptyReceiver)
		if !filters && !annotates && !stepSends {
			warnings = append(warnings, fmt.Sprintf("step %d has nothing to do", i+1))
		}
		for _, block := range []struct {
			name     string
			value    any
			required []string
		}{
			{"Tar1090", step.Annotate.Tar1090, []string{"URL"}},
			{"ADSB", step.Annotate.ADSB, []string{"APIKey"}},
			{"Discord", step.Send.Discord, []string{"URL"}},
			{"Webhook", step.Send.Webhook, []string{"URL"}},
			{"Mastodon", step.Send.Mastodon, []string{"Server", "AccessToken"}},
			{"NewRelic", step.Send.NewRelic, []string{"APIKey"}},
		} {
			value := reflect.ValueOf(block.value)
			if value.IsZero() {
				continue
			}
			for _, name := range block.required {
				if value.FieldByName(name).IsZero() {
					warnings = append(warnings, fmt.Sprintf("step %d: %s is not used: %s is not set", i+1, block.name, name))
				}
			}
		}
		sends = sends || slices.ContainsFunc([]Receiver{step.Send.Discord, step.Send.Webhook, step.Send.Mastodon, step.Send.NewRelic}, Receiver.Configured)
	}
	if !sends {
		warnings = append(warnings, "no receiver is configured, so messages go nowhere")
	}
	hub := c.ACARSProcessorSettings.ACARSHub
	if !slices.ContainsFunc([]string{hub.ACARS.Host, hub.VDLM2.Host}, func(h string) bool { return h != "" }) {
		warnings = append(warnings, "no ACARSHub host is set, so only -i receives messages")
	}
	return warnings
}
