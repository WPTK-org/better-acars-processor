package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"gomodules.xyz/envsubst"
	"gopkg.in/yaml.v3"
	decoder "sigs.k8s.io/yaml"
)

var (
	// Keys that still work under their old name.
	renamedKeys = map[string]string{
		"AboveSignaldBm": "AboveSignaldB",
		"BelowSignaldBm": "BelowSignaldB",
		"FromTower":      "FromGroundStation",
	}
	// Keys an older release had, with what takes their place.
	removedKeys = map[string]string{
		"Ollama":          "was removed in v2.0.0 and is ignored: use LLM, whose settings differ (see docs/llm.md)",
		"OpenAI":          "was removed in v2.0.0 and is ignored: use LLM, whose settings differ (see docs/llm.md)",
		"EnableProfiling": "was removed in v2.0.2 and is ignored: start the program with -profile-port and a port instead",
	}
)

// The settings that mark a receiver anyone can read. A key with one of these
// names that does nothing would leave a public feed treated as private.
var publicKeys = []string{"Public", "AllowUnredactedPublic"}

// publicKey is the setting key names, whatever its case and the space around
// it, or "".
func publicKey(key string) string {
	for _, setting := range publicKeys {
		if strings.EqualFold(strings.TrimSpace(key), setting) {
			return setting
		}
	}
	return ""
}

// misplacedKey is a public setting where no receiver has read it yet.
type misplacedKey struct {
	line               int
	path, key, setting string
}

// keyCheck compares the keys of a config with the settings there are.
type keyCheck struct {
	warnings []string
	// What stops the program.
	errs []error
	// Set when the tree differs from what was written, and is decoded instead.
	changed bool
	// Set for a key that the decoder does not take, whose error repeats the value.
	unreadable bool
	// The public settings no receiver has used, and the order they were found.
	misplaced map[*yaml.Node]misplacedKey
	order     []*yaml.Node
}

// findPublicKeys notes every public setting under n. Top-level x- keys are left
// alone: they hold anchors, which are checked wherever they are merged.
func (c *keyCheck) findPublicKeys(n *yaml.Node, path string, depth int) {
	for i, child := range n.Content {
		switch {
		case n.Kind == yaml.SequenceNode:
			c.findPublicKeys(child, fmt.Sprintf("%s[%d]", path, i), depth+1)
		case n.Kind == yaml.MappingNode && i%2 == 0:
			key, value := child, n.Content[i+1]
			if depth == 0 && strings.HasPrefix(key.Value, "x-") {
				continue
			}
			full := strings.TrimPrefix(path+"."+key.Value, ".")
			if setting := publicKey(key.Value); setting != "" {
				c.misplaced[key] = misplacedKey{key.Line, full, key.Value, setting}
				c.order = append(c.order, key)
			}
			c.findPublicKeys(value, full, depth+1)
		}
	}
}

func (c *keyCheck) misplacedErrors() (errs error) {
	for _, key := range c.order {
		found, ok := c.misplaced[key]
		switch {
		case !ok:
		case found.key != strings.TrimSpace(found.key):
			errs = errors.Join(errs, fmt.Errorf("line %d: %q does nothing: remove the space around %s", found.line, found.path, found.setting))
		default:
			errs = errors.Join(errs, fmt.Errorf("line %d: %s does nothing here: %s belongs under each receiver, such as Steps[].Send.Discord.%[3]s", found.line, found.path, found.setting))
		}
	}
	return errs
}

// CheckKeys warns about every key in config that is not exactly the name of a
// setting. The decoder matches names whatever their case, so a key that differs
// from another only in case is renamed here: the exact one is used. Merges are
// resolved here too, and each value is read as the setting it is for, so that the
// decoder reads the tree that was checked. The config to decode is returned. The
// error is for what the program must not start with: an undecodedError when the
// config cannot be read at all.
func CheckKeys(config []byte) (decode []byte, warnings []string, err error) {
	document, extra, err := parseDocument(config)
	if err != nil {
		return config, nil, undecodedError{err}
	}
	if len(document.Content) == 0 {
		return config, nil, nil
	}
	countAsEditor(&document, textLines(plainEnds(string(config))))
	budget := 100_000
	root := expandAliases(document.Content[0], &budget, false)
	if root == nil {
		return config, nil, undecodedError{errors.New("it expands to too many values, use fewer anchors")}
	}
	if root.Kind != yaml.MappingNode && root.ShortTag() != "!!null" {
		return config, nil, undecodedError{fmt.Errorf("line %d: it must be settings, each written as NAME: value", root.Line)}
	}
	c := keyCheck{misplaced: map[*yaml.Node]misplacedKey{}, errs: []error{extra}}
	c.resolve(root)
	c.findPublicKeys(root, "", 0)
	c.walk(root, reflect.TypeFor[Config](), "")
	values := valueCheck{report: true}
	values.read(root, reflect.TypeFor[Config](), nil, "")
	c.changed = c.changed || values.changed
	// An anchor used twice repeats what is wrong in it.
	said := map[string]bool{}
	var errs error
	for _, problem := range append(append(c.errs, c.misplacedErrors()), values.errs...) {
		if problem != nil && !said[problem.Error()] {
			said[problem.Error()] = true
			errs = errors.Join(errs, problem)
		}
	}
	if c.unreadable {
		return config, c.warnings, undecodedError{errs}
	}
	if !c.changed {
		return config, c.warnings, errs
	}
	keepPlainScalars(root)
	out, err := yaml.Marshal(root)
	if err != nil {
		return config, c.warnings, errors.Join(errs, err)
	}
	return out, c.warnings, errs
}

// holdsNUL is the error for a file with a NUL in it, which is no text: the
// substitution takes one for the end of the file and would leave out the rest.
func holdsNUL(config []byte) error {
	at := bytes.IndexByte(config, 0)
	if at < 0 {
		return nil
	}
	return fmt.Errorf("line %d: it holds a NUL character, so the file is damaged, or saved as UTF-16, as > does in Windows PowerShell: save it as UTF-8, or put back a copy that is whole", editorLine(string(config), at))
}

// parseDocument parses the first document of config, the only one the decoder
// reads. The lines of its nodes are those of textLines. extra is the error for a later
// document with anything in it. The library would leave the \r of a Windows line end in
// the comments.
func parseDocument(config []byte) (document yaml.Node, extra, err error) {
	if err := holdsNUL(config); err != nil {
		return document, nil, err
	}
	text := plainEnds(string(config))
	config = []byte(text)
	documents := yaml.NewDecoder(bytes.NewReader(config))
	if err := documents.Decode(&document); err != nil {
		if errors.Is(err, io.EOF) {
			return document, nil, nil
		}
		return document, nil, syntaxError(config, err)
	}
	for {
		var next yaml.Node
		if err := documents.Decode(&next); errors.Is(err, io.EOF) {
			return document, extra, nil
		} else if err != nil {
			return document, extra, syntaxError(config, err)
		}
		// A --- with nothing after it parses as a null with no text.
		n := next.Content[0]
		empty := n.Kind == yaml.ScalarNode && n.Value == "" && n.ShortTag() == "!!null"
		if !empty && extra == nil {
			countAsEditor(n, textLines(text))
			extra = fmt.Errorf("line %d: a second YAML document is not read: remove the --- before it", n.Line)
		}
	}
}

// unknownAlias is the library's error for an alias of no anchor. The name can be a
// secret that starts with * and has no quotes.
var unknownAlias = regexp.MustCompile(`^yaml: unknown anchor '(.*)' referenced$`)

// syntaxError is err, what the YAML library says of text, with the line the fault
// is on and nothing of what is written there. For what it did not find, the library
// gives the line before the start of the list or mapping the fault is in, which can
// be far away; the decoder, which reads in the same way, gives the line before the
// fault.
func syntaxError(text []byte, err error) error {
	lines := textLines(string(text))
	shown := editorLines(lines)
	at := func(line int) int { return shown[min(max(line, 1), len(shown))-1] }
	if alias := unknownAlias.FindStringSubmatch(err.Error()); alias != nil {
		used := regexp.MustCompile(`\*` + regexp.QuoteMeta(alias[1]) + `([\s,\]}]|$)`)
		where := ""
		for i, line := range lines {
			if line = withoutEnd(line); used.MatchString(line) && used.MatchString(core.WithoutComment(line)) {
				where = fmt.Sprintf("line %d: ", at(i+1))
				break
			}
		}
		return fmt.Errorf("yaml: %sa text that starts with * needs quotes: without them it is an alias, and no anchor has its name", where)
	}
	const missing = "did not find expected"
	if strings.Contains(err.Error(), missing) {
		var read any
		if decodeErr := decoder.Unmarshal(text, &read); decodeErr != nil {
			_, said, _ := strings.Cut(decodeErr.Error(), "yaml: ")
			found := yamlLine.FindStringSubmatch("yaml: " + said)
			if found != nil && found[1] != "" && strings.HasPrefix(found[2], missing) {
				line, _ := strconv.Atoi(found[1])
				return fmt.Errorf("yaml: line %d: %s", at(line+1), found[2])
			}
		}
	}
	found := yamlLine.FindStringSubmatch(err.Error())
	if found == nil || found[1] == "" {
		return err
	}
	line, _ := strconv.Atoi(found[1])
	return fmt.Errorf("yaml: line %d: %s", at(line), found[2])
}

// yamlLine is the line number and the words of an error of the YAML reader.
var yamlLine = regexp.MustCompile(`^yaml: (?:line (\d+): )?(.*)`)

// shapeChanging finds a reference that its value can change the shape of the
// text with: one with an operator (${X:5}, ${X:-d}), and one in an alias or an
// anchor, whose name must be that of one the text has. The words of SyntaxProblem
// are left out for a text that holds one, and the check's own are shown.
var shapeChanging = regexp.MustCompile(`\$\{\w*[^\w}]|[*&]\S*\$`)

// SyntaxProblem says in plain words why a config's text is not YAML that can be
// read, with the line it fails at, and is empty when it is. The text is tested as
// the program reads it, after the variables in it are replaced (here by the
// references that name them, so nothing of the environment is in the words). name
// is what the words call the config. They hold nothing of the machine.
func SyntaxProblem(data []byte, name string) string {
	// The name stands for the value only where the text keeps its shape.
	if shapeChanging.Match(data) || holdsNUL(data) != nil {
		return ""
	}
	// A variable that holds a value stands for its name alone: a reference with
	// braces is not a plain word in a flow mapping, which a value usually is. One
	// that is unset or empty leaves nothing, as it does when the config is loaded.
	//
	// shortcut: names stand in for values, so a value that holds YAML syntax (a
	// bracket, a colon and a space, a hash) can still change the shape; test the
	// shape of the real value when that turns up.
	text, err := envsubst.Eval(string(data), func(name string) string {
		if value, set := os.LookupEnv(name); set && value != "" {
			return name
		}
		return ""
	})
	if err != nil {
		return ""
	}
	_, _, err = parseDocument([]byte(text))
	if err == nil {
		return ""
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	found := yamlLine.FindStringSubmatch(first)
	switch {
	case found == nil:
		return name + " is not valid YAML."
	case found[1] == "":
		return name + " is not valid YAML: " + found[2] + "."
	}
	return name + " is not valid YAML at line " + found[1] + ": " + found[2] + "."
}

// keyTags are the tags of keys that the decoder reads as they are written. It
// decodes a !!binary one, which would hide its name from the checks.
var keyTags = []string{"!!str", "!!int", "!!float", "!!bool", "!!null", "!!timestamp", "!!merge"}

// isMerge tells whether the decoder merges at key: a quoted "<<" is a name like
// any other.
func isMerge(key *yaml.Node) bool {
	return key.Kind == yaml.ScalarNode && key.Value == "<<" && key.ShortTag() == "!!merge"
}

// resolve puts what each mapping under n merges in place of its <<: its own keys
// win over merged ones, and of a list of them the earlier wins, wherever the <<
// is written. A key set twice in one mapping is an error.
func (c *keyCheck) resolve(n *yaml.Node) {
	for _, child := range n.Content {
		c.resolve(child)
	}
	if n.Kind != yaml.MappingNode {
		return
	}
	var pairs []*yaml.Node
	var merge *yaml.Node
	own, mergeLine := map[string]int{}, 0
	twice := func(key *yaml.Node, first int) {
		c.errs = append(c.errs, fmt.Errorf("line %d: %q is set twice in one mapping, first on line %d", key.Line, key.Value, first))
		c.changed = true
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		if key.Kind != yaml.ScalarNode || key.ShortTag() == "!!null" {
			c.errs = append(c.errs, fmt.Errorf("line %d: a key must be a name: put quotes around a value that starts with {", key.Line))
			c.unreadable = true
		} else if !slices.Contains(keyTags, key.ShortTag()) {
			c.errs = append(c.errs, fmt.Errorf("line %d: a key tagged %s cannot be checked: write it as plain text", key.Line, key.ShortTag()))
		}
		switch {
		case isMerge(key) && merge != nil:
			twice(key, mergeLine)
		case isMerge(key):
			merge, mergeLine = value, key.Line
		case own[key.Value] != 0:
			twice(key, own[key.Value])
		default:
			own[key.Value] = key.Line
			pairs = append(pairs, key, value)
		}
	}
	if merge != nil {
		c.changed = true
		sources := []*yaml.Node{merge}
		if merge.Kind == yaml.SequenceNode {
			sources = merge.Content
		}
		for _, from := range sources {
			if from.Kind != yaml.MappingNode {
				c.errs = append(c.errs, fmt.Errorf("line %d: << needs a mapping or a list of them", mergeLine))
				continue
			}
			// Resolved already.
			for i := 0; i+1 < len(from.Content); i += 2 {
				if key := from.Content[i]; own[key.Value] == 0 {
					own[key.Value] = key.Line
					pairs = append(pairs, key, from.Content[i+1])
				}
			}
		}
	}
	n.Content = pairs
}

// keepPlainScalars makes the encoder write every value so that the decoder
// reads what was written. It would quote values such as yes, which are a boolean
// only while unquoted, write an empty null in a flow mapping as a string, and change
// the line ends of some | and > blocks.
func keepPlainScalars(n *yaml.Node) {
	switch {
	case n.Kind != yaml.ScalarNode:
	case n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0:
		n.Style = n.Style&^(yaml.LiteralStyle|yaml.FoldedStyle) | yaml.DoubleQuotedStyle
	case n.Style == 0:
		if n.ShortTag() == "!!null" && n.Value == "" {
			n.Value = "null"
		}
		n.Tag = ""
	}
	for _, child := range n.Content {
		keepPlainScalars(child)
	}
}

// settings lists the keys a struct type takes, with their types.
func settings(t reflect.Type) map[string]reflect.Type {
	found := map[string]reflect.Type{}
	for _, m := range members(t, "") {
		found[m.Name] = m.Field.Type
	}
	return found
}

func (c *keyCheck) walk(n *yaml.Node, t reflect.Type, path string) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case t.Kind() == reflect.Slice && n.Kind == yaml.SequenceNode:
		for i, item := range n.Content {
			c.walk(item, t.Elem(), fmt.Sprintf("%s[%d]", path, i))
		}
	case t.Kind() == reflect.Struct && n.Kind == yaml.MappingNode:
		c.walkMapping(n, t, path)
	}
}

// expandAliases copies n, putting a copy of what it names in place of every
// alias, so that a key can be renamed in one place and not in another. It gives
// up, returning nil, on a tree that grows past budget nodes. The decoder has no
// use for comments, so they are kept only when comments says so.
func expandAliases(n *yaml.Node, budget *int, comments bool) *yaml.Node {
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	// An anchor that holds itself also runs out of budget.
	if *budget--; *budget < 0 {
		return nil
	}
	copied := *n
	copied.Anchor = ""
	if !comments {
		copied.HeadComment, copied.LineComment, copied.FootComment = "", "", ""
	}
	copied.Content = make([]*yaml.Node, len(n.Content))
	for i, child := range n.Content {
		if copied.Content[i] = expandAliases(child, budget, comments); copied.Content[i] == nil {
			return nil
		}
	}
	return &copied
}

func (c *keyCheck) walkMapping(n *yaml.Node, t reflect.Type, path string) {
	known := settings(t)
	// Every key as written, and the settings given so far.
	written, used := map[string]bool{}, map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		written[n.Content[i].Value] = true
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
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
			case path == "" && strings.HasPrefix(name, "x-"):
				// It holds an anchor (see findPublicKeys).
				continue
			case canonical == "":
				if instead, removed := removedKeys[name]; removed {
					warn("%s", instead)
				} else {
					warn("is not a setting and is ignored")
				}
				continue
			case written[canonical] || used[canonical]:
				warn("is ignored because %s is also set", canonical)
				key.Value = "ignored " + name
				c.changed = true
				continue
			default:
				warn("should be written %s, and is read as that", canonical)
				name = canonical
			}
		}
		used[name] = true
		if publicKey(name) != "" {
			delete(c.misplaced, key)
			// The decoder would read nothing as false.
			if value.Kind == yaml.ScalarNode && value.ShortTag() == "!!null" {
				c.errs = append(c.errs, fmt.Errorf("line %d: %s has no value: write true or false", key.Line, full))
			}
		}
		if newName, ok := renamedKeys[name]; ok {
			warn("is now called %s: the old name works until %s", newName, core.OldNamesUntil)
		}
		c.walk(value, known[name], strings.TrimSuffix(full, key.Value)+name)
	}
}

// StepWarnings reports a config that loads but cannot do anything useful.
func StepWarnings(c Config) (warnings []string) {
	sends := false
	for i, step := range c.Steps {
		if kinds := StepKinds(step); !kinds.Filters && !kinds.Annotates && !kinds.Sends && !step.Redact.Enabled {
			warnings = append(warnings, fmt.Sprintf("step %d has nothing to do", i+1))
		}
		for j, builtin := range step.Filter.Builtins() {
			block := "Builtin"
			if j > 0 {
				block = "Unless"
			}
			for _, doubt := range builtin.Doubts() {
				warnings = append(warnings, fmt.Sprintf("step %d: %s: %s", i+1, block, doubt))
			}
		}
		if u := step.Send.Discord.URL; u != "" && !strings.HasPrefix(u, "file:") && !core.IsDiscordWebhook(u) {
			warnings = append(warnings, fmt.Sprintf("step %d: Discord: URL is not a Discord webhook address (https://discord.com/api/webhooks/...)", i+1))
		}
		sends = sends || slices.ContainsFunc(step.Send.Modules(), core.Receiver.Configured)
	}
	for _, group := range c.moduleGroups() {
		for _, m := range group.modules {
			info := m.Info()
			// Said once, however many steps ask.
			if w, ok := m.(interface{ EndpointWarning() string }); ok {
				if warning := w.EndpointWarning(); warning != "" && !slices.Contains(warnings, warning) {
					warnings = append(warnings, warning)
				}
			}
			if p, ok := m.(interface{ PointlessAllow() bool }); ok && p.PointlessAllow() {
				warnings = append(warnings, fmt.Sprintf("%s: %s: AllowUnredactedPublic does nothing without Public: true", group.name, info.Block))
			}
			if value := reflect.ValueOf(m).Elem(); !value.IsZero() {
				for _, name := range info.Required {
					if value.FieldByName(name).IsZero() {
						warnings = append(warnings, fmt.Sprintf("%s: %s is not used: %s is not set", group.name, info.Block, name))
					}
				}
			}
			for _, tpl := range info.Templates {
				if tpl.JSON && m.Configured() && receivers.UnescapedJSON(m.Name(), tpl.Value) {
					warnings = append(warnings, fmt.Sprintf("%s: %s: %s puts a value in without json: a quote or line break in a message makes it invalid, write {{ json (index . \"ACARSProcessor.MessageText\") }} with no quotes around it", group.name, info.Block, tpl.Name))
				}
			}
		}
	}
	sends = sends || slices.ContainsFunc(c.Digest.Send.Modules(), core.Receiver.Configured)
	warnings = append(warnings, fieldWarnings(c)...)
	if c.ACARSProcessorSettings.ACARSHub.Intake.KeepPartialBlocks {
		warnings = append(warnings, "ACARSHub.Intake.KeepPartialBlocks is on: partial messages can affect filter results")
	}
	if c.ACARSProcessorSettings.HTTPServer.Tracks && slices.ContainsFunc(c.Steps, func(s ProcessingStep) bool { return s.Redact.Enabled }) {
		warnings = append(warnings, "HTTPServer.Tracks keeps nothing while a step redacts, as tracks would name the aircraft")
	}
	if c.ACARSProcessorSettings.HTTPServer.Address != "" { //nolint:staticcheck // the deprecated key is still reported as set
		warnings = append(warnings, "HTTPServer.Address is deprecated and works until "+core.OldNamesUntil+": start the program with -listen or ACARS_PROCESSOR_LISTEN instead, which win over it. A container image sets ACARS_PROCESSOR_LISTEN=:15580, so there this value is ignored, and \"off\" in it does not turn the server off")
	}
	if c.ACARSProcessorSettings.ProfilingPort != 0 { //nolint:staticcheck // the deprecated key is still reported as set
		warnings = append(warnings, "ProfilingPort is deprecated and works until "+core.OldNamesUntil+": start the program with -profile-port or ACARS_PROCESSOR_PROFILE_PORT instead, which win over it")
	}
	receives := slices.ContainsFunc(core.FeedsOf(c.ACARSProcessorSettings.ACARSHub), core.Feed.Used)
	switch {
	case !receives && !sends:
		warnings = append(warnings, "no ACARSHub host or listener is set and no receiver is configured, so only -i receives messages, which go nowhere")
	case !receives:
		warnings = append(warnings, "no ACARSHub host or listener is set, so only -i receives messages")
	case !sends:
		warnings = append(warnings, "no receiver is configured, so messages go nowhere")
	}
	return warnings
}
