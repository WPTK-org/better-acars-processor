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
	// How many keys were renamed in the tree so that decoding skips them.
	renamed int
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
	budget := 100_000
	root := expandAliases(document.Content[0], &budget)
	if root == nil {
		return config, []string{"the keys were not checked: the config expands to too many values"}
	}
	c := keyCheck{}
	c.walk(root, reflect.TypeFor[Config](), "", 0)
	if c.renamed == 0 {
		return config, c.warnings
	}
	keepPlainScalars(root)
	out, err := yaml.Marshal(root)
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
		case name == "-" || !field.IsExported():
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

// mapping is what is known of one mapping and everything merged into it.
type mapping struct {
	known map[string]reflect.Type
	// Every key as written.
	written map[string]bool
	// The settings given so far, and the keys that were kept.
	used, kept map[string]bool
}

func (c *keyCheck) walkMapping(n *yaml.Node, t reflect.Type, path string, depth int) {
	m := mapping{known: settings(t), written: map[string]bool{}, used: map[string]bool{}, kept: map[string]bool{}}
	writtenKeys(n, m.written, depth)
	c.walkKeys(n, m, path, depth)
}

// writtenKeys collects the keys of n and of what is merged into it.
func writtenKeys(n *yaml.Node, keys map[string]bool, depth int) {
	if depth > 30 {
		return
	}
	if n.Kind == yaml.SequenceNode {
		for _, item := range n.Content {
			writtenKeys(item, keys, depth+1)
		}
		return
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == "<<" {
			writtenKeys(n.Content[i+1], keys, depth+1)
		} else {
			keys[n.Content[i].Value] = true
		}
	}
}

// expandAliases copies n, putting a copy of what it names in place of every
// alias, so that a key can be renamed in one place and not in another. It gives
// up, returning nil, on a tree that grows past budget nodes.
func expandAliases(n *yaml.Node, budget *int) *yaml.Node {
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	// An anchor that holds itself also runs out of budget.
	if *budget--; *budget < 0 {
		return nil
	}
	copied := *n
	copied.Anchor = ""
	copied.Content = make([]*yaml.Node, len(n.Content))
	for i, child := range n.Content {
		if copied.Content[i] = expandAliases(child, budget); copied.Content[i] == nil {
			return nil
		}
	}
	return &copied
}

// walkKeys checks the keys of n and then of what is merged into it, so that
// n's own keys come first.
func (c *keyCheck) walkKeys(n *yaml.Node, m mapping, path string, depth int) {
	if depth > 30 || n.Kind != yaml.MappingNode {
		return
	}
	var merges []int
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		if key.Value == "<<" {
			merges = append(merges, i+1)
			continue
		}
		name := key.Value
		// A key already kept overrides this merged one.
		if m.kept[name] {
			continue
		}
		full := name
		if path != "" {
			full = path + "." + name
		}
		warn := func(format string, args ...any) {
			c.warnings = append(c.warnings, fmt.Sprintf("line %d: %s ", key.Line, full)+fmt.Sprintf(format, args...))
		}
		if _, ok := m.known[name]; !ok {
			canonical := ""
			for setting := range m.known {
				if strings.EqualFold(setting, name) {
					canonical = setting
				}
			}
			switch {
			case canonical == "":
				if release, removed := removedKeys[name]; removed {
					warn("was removed in %s and is ignored: use LLM, whose settings differ (see docs/llm.md)", release)
				} else {
					warn("is not a setting and is ignored")
				}
				m.kept[name] = true
				continue
			case m.written[canonical] || m.used[canonical]:
				warn("is ignored because %s is also set", canonical)
				key.Value = "ignored " + name
				c.renamed++
				continue
			default:
				warn("should be written %s: it is used for now, a later release rejects it", canonical)
				name = canonical
			}
		}
		m.used[name] = true
		m.kept[key.Value] = true
		if newName, ok := renamedKeys[name]; ok {
			warn("is now called %s: the old name stops working in a later release", newName)
		}
		c.walk(value, m.known[name], strings.TrimSuffix(full, key.Value)+name, depth+1)
	}
	// <<: *anchor, or a list of them.
	for _, i := range merges {
		merged := []*yaml.Node{n.Content[i]}
		if n.Content[i].Kind == yaml.SequenceNode {
			merged = n.Content[i].Content
		}
		for _, from := range merged {
			c.walkKeys(from, m, path, depth+1)
		}
	}
}

// stepWarnings reports a config that loads but cannot do anything useful.
func stepWarnings(c Config) (warnings []string) {
	sends := false
	for i, step := range c.Steps {
		if kinds := stepKinds(step); !kinds.filters && !kinds.annotates && !kinds.sends && !step.Redact.Enabled {
			warnings = append(warnings, fmt.Sprintf("step %d has nothing to do", i+1))
		}
		if u := step.Send.Discord.URL; u != "" && !strings.HasPrefix(u, "file:") && !isDiscordWebhook(u) {
			warnings = append(warnings, fmt.Sprintf("step %d: Discord: URL is not a Discord webhook address (https://discord.com/api/webhooks/...)", i+1))
		}
		sends = sends || slices.ContainsFunc(step.Send.modules(), Receiver.Configured)
	}
	for _, group := range c.moduleGroups() {
		for _, m := range group.modules {
			info := m.info()
			if value := reflect.ValueOf(m).Elem(); !value.IsZero() {
				for _, name := range info.required {
					if value.FieldByName(name).IsZero() {
						warnings = append(warnings, fmt.Sprintf("%s: %s is not used: %s is not set", group.name, info.block, name))
					}
				}
			}
			for _, tpl := range info.templates {
				if tpl.json && m.Configured() && unescapedJSON(m.Name(), tpl.value) {
					warnings = append(warnings, fmt.Sprintf("%s: %s: %s puts a value in without json: a quote or line break in a message makes it invalid, write {{ json (index . \"ACARSProcessor.MessageText\") }} with no quotes around it", group.name, info.block, tpl.name))
				}
			}
		}
	}
	sends = sends || slices.ContainsFunc(c.Digest.Send.modules(), Receiver.Configured)
	warnings = append(warnings, unknownFieldWarnings(c)...)
	if !sends {
		warnings = append(warnings, "no receiver is configured, so messages go nowhere")
	}
	if !slices.ContainsFunc(c.ACARSProcessorSettings.ACARSHub.feeds(), feed.used) {
		warnings = append(warnings, "no ACARSHub host or listener is set, so only -i receives messages")
	}
	return warnings
}
