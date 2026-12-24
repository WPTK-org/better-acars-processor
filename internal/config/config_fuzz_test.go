package config_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"gomodules.xyz/envsubst"
	"gopkg.in/yaml.v3"
	sigs "sigs.k8s.io/yaml"
)

// The fuzz tests run their seeds in `go test`. To search for new inputs:
// go test -run '^$' -fuzz FuzzEdit -fuzztime 1m -fuzzminimizetime 5s ./internal/config

// maxFuzzText is the longest config that is tried: a longer one only takes more time.
const maxFuzzText = 16 << 10

// oddFiles are configs of shapes that the other tests have none of: what a person may
// write and seldom does, and what nobody would type.
func oddFiles() map[string]string {
	const head = "ACARSProcessorSettings:\n  LogLevel: info   # loud\n\n"
	const step = "Steps:\n  - Filter:\n      LLM: {Model: m, UserPrompt: x, URL: 'http://127.0.0.1:1/v1'}\n  - Send:\n      Webhook: {URL: 'https://hooks.invalid/made-up-secret', Method: PUT}\n"
	nested := func(open, end string, levels int) string {
		return head + "x-deep: " + strings.Repeat(open, levels) + strings.Repeat(end, levels) + "\nSteps: []\n"
	}
	aliases := "x-0: &a0 [H1, H1]\n"
	for i := range 9 {
		aliases += fmt.Sprintf("x-%d: &a%d [*a%d, *a%d, *a%d, *a%d, *a%d, *a%d]\n", i+1, i+1, i, i, i, i, i, i)
	}
	return map[string]string{
		"nothing":            "",
		"only a comment":     "# later\n",
		"plain":              head + step,
		"Windows":            strings.ReplaceAll(head+step, "\n", "\r\n"),
		"\\r before Windows": strings.Replace(head+step, "\n", "\r\r\n", 4) + "# end\r",
		"\\r at first":       "# a\r" + step,
		"separators first":   "# a\u2028# b\u2029# c\u0085\n" + step,
		"some lines Windows": strings.Replace(head+step, "\n", "\r\n", 2),
		"old Mac":            strings.ReplaceAll(head+step, "\n", "\r"),
		"byte order mark":    "\ufeff" + head + step,
		"mark and comment":   "\ufeff# made up\r\n\r\n" + strings.ReplaceAll(head+step, "\n", "\r\n"),
		"not UTF-8":          head + "Steps: [{Send: {Webhook: {Method: \"\xff\xfe\"}}}]\n",
		"NUL":                head + "x: \"\\0\"\n" + step,
		"NUL byte":           head + "Steps:\n  - Filter: {Builtin: {HasText: true}}\n# \x00\n  - Filter: {Builtin: {HasText: false}}\n",
		"host alone":         head + "Steps:\n  - Filter:\n      LLM: {Model: m, UserPrompt: x, URL: 'http://host.invalid'}\n",
		"directive":          "%YAML 1.1\n---\n" + head + step,
		"document marks":     "# top\n---\n# under\n" + head + step + "...\n",
		"two documents":      head + "---\n" + step,
		"no last line end":   head + "Steps:\n  - Filter: {Builtin: {HasText: true}}",
		"flow over lines":    head + "Steps: [\n  # one\n  {Filter: {Builtin: {HasText: true}}}, # two\n  {Send: {Discord: {URL: 'https://hooks.invalid/a'}}},\n]\n",
		"one flow line":      "{ACARSProcessorSettings: {LogLevel: info}, Steps: [{Filter: {Builtin: {HasText: true}, LLM: }}]}",
		"quoted keys":        head + "\"Steps\":\n  - 'Filter': {\"Builtin\": {'HasText': true}}\n",
		"question marks":     head + "? Steps\n: - ? Filter\n    : {Builtin: {HasText: true}}\n",
		"another case":       "acarsprocessorsettings:\n  LOGLEVEL: info\nSTEPS:\n  - filter: {builtin: {hastext: true}}\n",
		"written twice":      head + "Steps:\n  - Filter: {Builtin: {HasText: true, hastext: false}}\n",
		"old words":          head + "Steps:\n  - Filter: {Builtin: {HasText: yes, More: off, Labels: [NO, 00, 07, 1_0, 0x10, 1e3, ~, null]}}\n",
		"tags":               head + "Steps: !!seq\n  - Filter: !!map {Builtin: {HasText: !!bool \"true\", Labels: [!!str 5, !!binary SDE=, !own H1]}}\n",
		"set and pairs":      head + "Steps:\n  - Filter: {Builtin: {Labels: !!set {H1, 5Z}}}\n  - Send: !!omap [Webhook: {Method: PUT}]\n",
		"nothing in it":      "Digest:\nACARSProcessorSettings:\n  LogLevel:\nSteps:\n  -\n  - Filter:\n  - Filter: {Builtin: }\n",
		"tabs":               "ACARSProcessorSettings:\n  LogLevel:\tinfo\t# loud\nSteps: []\t\n",
		"line separators":    head + "Steps:\n  - Send: {Webhook: {Method: \"a\u0085b\u2028c\", PayloadGoTemplate: 'x\u2029y'}}\n",
		"other scripts":      head + "Steps:\n  - Annotate: {Label: {Enabled: true, Descriptions: {\u00e9: \"caf\u00e9\", \u65e5: \U0001F6EB}}}\n",
		"block texts":        withPrompt(">", "\nSay yes to:\n  - turbulence\n\n\nSay no.", 2),
		"comments":           awkwardComments,

		"value from an anchor":     "x: &lvl info\nACARSProcessorSettings:\n  LogLevel: *lvl\nSteps: []\n",
		"anchor in what is edited": "ACARSProcessorSettings:\n  LogLevel: &lvl info\n  Timezone: UTC\nx: *lvl\nSteps:\n  - Send: {Webhook: {Method: *lvl}}\n",
		"steps from an anchor":     "x-s: &s\n  - &one Filter: {Builtin: {HasText: true}}\n  - Filter: {Builtin: {HasText: false}}\n" + head + "Steps: *s\n",
		"the same step twice":      head + "Steps:\n  - &one\n    Filter: {Builtin: {HasText: true, Labels: [H1]}}\n  - *one\n  - *one\n",
		"key from an anchor":       head + "x: &k HasText\nSteps:\n  - Filter: {Builtin: {*k : true}}\n",
		"anchors of one name":      head + "x: &a {HasText: true}\ny: &a {HasText: false}\nSteps:\n  - Filter: {Builtin: *a}\n",
		"anchor of itself":         head + "Steps: &s\n  - Filter: {Builtin: {Labels: *s}}\n",
		"merge":                    head + "x: &x {Method: PUT, URL: 'https://hooks.invalid/a'}\nSteps:\n  - Send:\n      Webhook:\n        <<: *x\n        Method: POST\n",
		"merge of two":             head + "v: &v {PayloadGoTemplate: text}\nw: &w {<<: *v}\nx: &x {Method: PUT}\ny: &y {<<: *x, URL: 'https://hooks.invalid/a'}\nSteps:\n  - Send: {Webhook: {<<: [*y, *w, {Method: GET}]}}\n",
		"merge twice":              head + "x: &x {Method: PUT}\ny: &y {URL: 'https://hooks.invalid/a'}\nSteps:\n  - Send:\n      Webhook:\n        <<: *x\n        <<: *y\n",
		"merge of a list":          head + "x: &x [H1]\nSteps:\n  - Filter: {Builtin: {<<: *x}}\n",
		"merge at the top":         "x: &x\n  Steps:\n    - Filter: {Builtin: {HasText: true}}\n" + head + "<<: *x\n",
		"merge quoted":             head + "Steps:\n  - Send: {Webhook: {\"<<\": {Method: PUT}}}\n",
		"many aliases":             aliases + head + "Steps:\n  - Filter: {Builtin: {Labels: *a9}}\n",
		"deep lists":               nested("[", "]", 500),
		"deep maps":                nested("{a: ", "}", 500),
		"deep under a setting":     head + "Steps:\n  - Filter: {Builtin: {Labels: " + strings.Repeat("[", 100) + strings.Repeat("]", 100) + "}}\n",

		"variable":                "ACARSProcessorSettings:\n  LogLevel: info\n  Timezone: ${BAP_TEST_ZONE}\nSteps:\n  - Send: {Webhook: {URL: '${BAP_TEST_HOOK}', Method: \"${BAP_TEST_NONE:-PUT}\"}}\n",
		"variable in an error":    "ACARSProcessorSettings:\n  LogLevel: ${BAP_TEST_HOOK}\nSteps: []\n",
		"variable that is a list": head + "Steps:\n  - Filter:\n      Builtin:\n        Labels: ${BAP_TEST_LIST}\n",
		"variable in brackets":    head + "Steps:\n  - Filter: {Builtin: {Labels: [${BAP_TEST_ZONE}]}}\n",
		"variable as a key":       head + "${BAP_TEST_NONE:-Steps}:\n  - Filter: {Builtin: {HasText: true}}\n",
		"variable over values":    head + "Steps:\n  - Send: {Webhook: {Method: \"${BAP_TEST_NONE:-\", URL: \"}https://hooks.invalid/a\"}}\n",
		"variable not closed":     head + "# ${BAP_TEST_ZONE\n" + step,
		"dollars":                 head + "Steps:\n  - Send: {Webhook: {Method: 'a$$b$c', PayloadGoTemplate: '{{$x := 1}}$$$'}} # $$\n",
	}
}

// The variables of the odd files. The first is as no config here says it, so that it
// can be looked for.
var fuzzVariables = map[string]string{
	"BAP_TEST_HOOK": "https://hooks.invalid/only-in-the-environment",
	"BAP_TEST_ZONE": "UTC",
	"BAP_TEST_LIST": "[H1, 5Z]",
}

// within runs what is tried on text, and ends the program with the text when it takes
// so long that it hangs: the fuzzer itself waits for ever.
func within(t *testing.T, text string, try func()) {
	t.Helper()
	late := time.AfterFunc(time.Minute, func() { panic(fmt.Sprintf("a minute was not enough for %q", text)) })
	defer late.Stop()
	try()
}

// loads is what the program's own decoder makes of text, as plain values: what the
// settings are read from.
func loads(text string) (any, error) {
	filled, err := envsubst.EvalEnv(text)
	if err != nil {
		return nil, err
	}
	// Of a setting that is written twice, this renames the one that does not count.
	decode, _, err := config.CheckKeys([]byte(filled))
	if err != nil {
		return nil, err
	}
	var v any
	err = sigs.Unmarshal(decode, &v)
	return v, err
}

// FuzzLoader checks that no file ends the program or makes it hang, that a file always
// gets the same answer, that no secret and no variable is in what is said and shown of
// it, that each step the program runs is shown, and that a file with a NUL is refused with
// the line it is on.
func FuzzLoader(f *testing.F) {
	hostAlone, saysNUL := regexp.MustCompile(`^\w+://[^/?#@]+$`), regexp.MustCompile(`: line \d+: it holds a NUL`)
	for name, value := range fuzzVariables {
		f.Setenv(name, value)
	}
	files := oddFiles()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		f.Add(files[name])
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > maxFuzzText {
			return
		}
		within(t, text, func() {
			said := func(opts config.Options) (config.Loaded, string, error) {
				loaded, warnings, err := config.Parse([]byte(text), dir, opts)
				return loaded, fmt.Sprintf("%v\n%s", err, strings.Join(warnings, "\n")), err
			}
			loaded, first, err := said(config.Options{Sandbox: true})
			if _, again, _ := said(config.Options{Sandbox: true}); again != first {
				t.Errorf("read twice, it is said\n%s\nand\n%s", first, again)
			}
			if strings.Contains(text, "\x00") && (err == nil || !saysNUL.MatchString(err.Error())) {
				t.Errorf("of a file with a NUL it is said: %v", err)
			}
			_, hidden, _ := said(config.Options{Sandbox: true, HideEnvironment: true})
			view := config.View([]byte(text), dir)
			shown, marshalErr := json.Marshal(view)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			// The view has the file as it is written: what a variable adds to it is not there.
			if err == nil && !strings.Contains(text, "${") && len(view.Steps) != len(loaded.Config.Steps) {
				t.Errorf("%d steps are run and %d are shown", len(loaded.Config.Steps), len(view.Steps))
			}
			if variable := fuzzVariables["BAP_TEST_HOOK"]; strings.Contains(hidden+string(shown), variable) && !strings.Contains(text, variable) {
				t.Errorf("a variable is given away: %s\n%s", hidden, shown)
			}
			for _, secret := range config.SecretCanaries(&loaded.Config) {
				// One that is short, or is there for something else too, tells nothing. The
				// host of an address is shown, and may be all of it.
				if len(secret) > 7 && !hostAlone.MatchString(secret) && strings.Count(text, secret) == 1 && (strings.Contains(first, secret) || strings.Contains(string(shown), secret)) {
					t.Errorf("the secret %q is given away: %s\n%s", secret, first, shown)
				}
			}
		})
	})
}

// fuzzEdit is one edit of a config and what it means: want is the values that the
// loader read before it, changed by hand.
type fuzzEdit struct {
	ops  []config.Op
	want any
}

// picker takes choices from the bytes of a fuzz input, 0 when there are no more.
type picker struct{ bytes []byte }

func (p *picker) of(n int) int {
	if len(p.bytes) == 0 || n < 2 {
		return 0
	}
	b := p.bytes[0]
	p.bytes = p.bytes[1:]
	return int(b) % n
}

var topSettings = []string{"ACARSProcessorSettings", "Digest", "Steps"}

// editKinds is how many kinds of edit there are to pick from.
const editKinds = 10

// editOf picks an edit of the config that is read as tree and has the steps shown.
func editOf(p *picker, tree any, shown []string, ids []string, value string) fuzzEdit {
	type spot struct {
		path []any
		at   any
	}
	var values, lists []spot
	var walk func(v any, path []any)
	walk = func(v any, path []any) {
		path = slices.Clone(path)
		if len(path) > 1 && (len(path) > 2 || path[0] != "Steps") {
			values = append(values, spot{path, v})
		}
		switch v := v.(type) {
		case []any:
			if len(path) > 1 {
				lists = append(lists, spot{path, v})
			}
			for i, child := range v {
				walk(child, append(path, i))
			}
		case map[string]any:
			for _, key := range slices.Sorted(maps.Keys(v)) {
				// What is at the top for its anchor alone is no setting.
				if len(path) > 0 || slices.ContainsFunc(topSettings, func(name string) bool { return strings.EqualFold(name, key) }) {
					walk(v[key], append(path, key))
				}
			}
		}
	}
	walk(tree, nil)
	set := func(path []any, v any) fuzzEdit {
		return fuzzEdit{[]config.Op{{Op: "set", Path: path, Value: v}}, changed(tree, path, func(any) (any, bool) { return v, true })}
	}
	steps, _ := childOf(tree, "Steps").([]any)
	inList := func(path []any, list []any) fuzzEdit {
		return fuzzEdit{want: changed(tree, path, func(any) (any, bool) { return list, true })}
	}
	switch kind := p.of(editKinds); {
	case kind == 1 && len(values) > 0:
		at := values[p.of(len(values))]
		switch v := at.at.(type) {
		case bool:
			return set(at.path, !v)
		case float64:
			return set(at.path, 3.0)
		case string:
			return set(at.path, value)
		}
	case kind == 2 && len(values) > 0:
		at := values[p.of(len(values))]
		if _, named := at.path[len(at.path)-1].(string); named {
			return fuzzEdit{[]config.Op{{Op: "unset", Path: at.path}}, changed(tree, at.path, func(any) (any, bool) { return nil, false })}
		}
	case kind >= 3 && kind <= 5 && len(lists) > 0:
		at := lists[p.of(len(lists))]
		list, _ := at.at.([]any)
		from := p.of(len(list))
		switch {
		case kind == 3 && (len(list) == 0 || isText(list[0])):
			e := inList(at.path, slices.Insert(slices.Clone(list), from, any(value)))
			e.ops = []config.Op{{Op: "insertItem", Path: at.path, Index: &from, Value: value}}
			return e
		case kind == 4 && len(list) > 0:
			e := inList(at.path, slices.Delete(slices.Clone(list), from, from+1))
			e.ops = []config.Op{{Op: "deleteItem", Path: at.path, Index: &from}}
			return e
		case kind == 5 && len(list) > 0:
			to := p.of(len(list))
			e := inList(at.path, slices.Insert(slices.Delete(slices.Clone(list), from, from+1), to, list[from]))
			e.ops = []config.Op{{Op: "moveItem", Path: at.path, From: &from, To: &to}}
			return e
		}
	case kind == 6:
		at, step := p.of(len(steps)+1), map[string]any{"Send": map[string]any{"Webhook": map[string]any{"Method": value}}}
		e := inList([]any{"Steps"}, slices.Insert(slices.Clone(steps), at, any(step)))
		e.ops = []config.Op{{Op: "insertStep", Index: &at, Step: step}}
		return e
	case kind == 7 && len(steps) > 0:
		from, to := p.of(len(steps)), p.of(len(steps))
		e := inList([]any{"Steps"}, slices.Insert(slices.Delete(slices.Clone(steps), from, from+1), to, steps[from]))
		e.ops = []config.Op{{Op: "moveStep", From: &from, To: &to}}
		return e
	case kind == 8 && len(steps) > 0:
		at := p.of(len(steps))
		e := inList([]any{"Steps"}, slices.Delete(slices.Clone(steps), at, at+1))
		e.ops = []config.Op{{Op: "deleteStep", Index: &at}}
		if len(shown) == len(steps) && p.of(2) == 1 {
			// It is saved as the page shows it, with a comment, so nothing else is another.
			return fuzzEdit{[]config.Op{{Op: "setStepYAML", Index: &at, YAML: shown[at] + "\n# made up\n"}}, tree}
		}
		return e
	case kind == 9 && len(ids) > 0:
		// Away and back, in a file with no other change: there it has one place.
		at := p.of(len(ids))
		return fuzzEdit{[]config.Op{{Op: "deleteStep", Index: &at}, {Op: "revertStep", ID: ids[at]}}, tree}
	}
	return set([]any{"ACARSProcessorSettings", "LogLevel"}, "debug")
}

func isText(v any) bool { _, ok := v.(string); return ok }

// keyOf is how a mapping writes the setting name.
func keyOf(m map[string]any, name string) string {
	if _, exact := m[name]; !exact {
		for _, key := range slices.Sorted(maps.Keys(m)) {
			if strings.EqualFold(key, name) {
				return key
			}
		}
	}
	return name
}

func childOf(v any, name string) any {
	m, _ := v.(map[string]any)
	return m[keyOf(m, name)]
}

// changed is a copy of v with what is at path changed by edit, which says whether
// anything is left there.
func changed(v any, path []any, edit func(any) (any, bool)) any {
	if len(path) == 0 {
		v, _ = edit(v)
		return v
	}
	if list, ok := v.([]any); ok {
		list = slices.Clone(list)
		i := path[0].(int)
		list[i] = changed(list[i], path[1:], edit)
		return list
	}
	m, _ := v.(map[string]any)
	if m = maps.Clone(m); m == nil {
		m = map[string]any{}
	}
	key := keyOf(m, path[0].(string))
	next := changed(m[key], path[1:], edit)
	if _, left := edit(nil); len(path) == 1 && !left {
		delete(m, key)
		return m
	}
	m[key] = next
	return m
}

// withoutEmpty is v without the settings that have nothing in them, which mean the
// same as those that are not there, and without those that are ignored.
func withoutEmpty(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, child := range v {
			if child = withoutEmpty(child); child != nil && !strings.HasPrefix(key, "ignored ") {
				out[key] = child
			}
		}
		if len(out) > 0 {
			return out
		}
		return nil
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = withoutEmpty(child)
		}
		if len(out) > 0 {
			return out
		}
		return nil
	}
	return v
}

// refusal tells whether err is one that says which edit cannot be made, and why.
func refusal(err error) bool {
	for _, kind := range []any{new(*config.OpError), new(*config.YAMLError), new(*config.LimitError), new(*config.ReferenceError), new(*config.OutsideError), new(*config.SecretNeededError), new(*config.ExistsError)} {
		if errors.As(err, kind) {
			return true
		}
	}
	return false
}

// notThere is what the edits say of a place that the file does not have. editOf names only
// places that the loader read, so an edit of one must find it, unless a variable is written
// there and has the list in it.
var notThere = regexp.MustCompile(`so there is no (step|item|place) |: there is no (running )?step |is not a (list|mapping|move)$`)

// stepIDs is the ids of the steps of a file that nothing has edited yet.
func stepIDs(text string) (ids []string) {
	for i := range config.StepNodes([]byte(text)) {
		ids = append(ids, fmt.Sprint("s", i+1))
	}
	return ids
}

// Each kind of edit is made in a file that has nothing odd in it: were all refused,
// FuzzEdit would find nothing.
func TestAPlainFileTakesEachKindOfEdit(t *testing.T) {
	for name, value := range fuzzVariables {
		t.Setenv(name, value)
	}
	dir := t.TempDir()
	for _, name := range []string{"plain", "comments", "Windows"} {
		text := oddFiles()[name]
		tree, err := loads(text)
		if err != nil {
			t.Fatal(name, err)
		}
		shown, ids := config.View([]byte(text), dir).Steps, stepIDs(text)
		for kind := range editKinds {
			edit := editOf(&picker{[]byte{byte(kind)}}, tree, shown, ids, "word")
			if _, err := config.ApplyOpsConfirmed([]byte(text), nil, nil, edit.ops, dir, true); err != nil {
				t.Errorf("%s: %+v is refused: %v", name, edit.ops, err)
			}
		}
	}
}

// wholeReference is a reference that is all in one place.
var wholeReference = regexp.MustCompile(`\$\{\w+(:-\w*)?\}`)

// ownReferences tells whether each reference in text is closed in the value it is in, and
// is a value. An edit cannot follow one that runs on into other text, or that names a
// setting, and says nothing then.
func ownReferences(text string) bool {
	if strings.Contains(wholeReference.ReplaceAllString(text, ""), "${") {
		return false
	}
	var doc yaml.Node
	if yaml.Unmarshal([]byte(text), &doc) != nil {
		return false
	}
	var inKey func(n *yaml.Node) bool
	inKey = func(n *yaml.Node) bool {
		for i, child := range n.Content {
			if n.Kind == yaml.MappingNode && i%2 == 0 && strings.Contains(child.Value, "${") || inKey(child) {
				return true
			}
		}
		return false
	}
	return !inKey(&doc)
}

// FuzzEdit checks that an edit of any file that loads is refused, or makes a file that
// the loader reads as the old one with that change and no other. It makes up to three
// edits, one after the other. What is kept of the text and its comments is for
// TestEveryCommentStaysAsOftenAsItWas and TestRevertStepGivesTheTextBack.
func FuzzEdit(f *testing.F) {
	for name, value := range fuzzVariables {
		f.Setenv(name, value)
	}
	files, values := oddFiles(), []string{"word", "two\nlines ", "$$ a: b", "#", "no"}
	add := func(name string, kind int) {
		// Another kind at another place of each, with and without the password.
		k := byte(kind)
		f.Add(files[name], []byte{k, k / 2, k / 3, k + 3, k / 5, k / 7, k + 6, k / 2, 1}, values[kind%len(values)], kind%2 == 0)
	}
	for i, name := range slices.Sorted(maps.Keys(files)) {
		add(name, i)
	}
	for _, name := range []string{"comments", "merge of two", "steps from an anchor", "the same step twice", "\\r at first", "separators first", "mark and comment"} {
		for kind := range editKinds {
			add(name, kind)
		}
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, text string, choice []byte, value string, confirmed bool) {
		if len(text) > maxFuzzText || len(value) > 1000 || !utf8.ValidString(value) {
			return
		}
		before, err := loads(text)
		if err != nil || !ownReferences(text) {
			return
		}
		if _, _, err := config.Parse([]byte(text), dir, config.Options{Sandbox: true}); err != nil {
			return
		}
		within(t, text, func() {
			now, pick := &config.Edit{}, &picker{choice}
			for round := 0; round < 3 && (round == 0 || len(pick.bytes) > 0); round++ {
				was := text
				if now.Data != nil {
					was = string(now.Data)
				}
				var ids []string
				if round == 0 {
					ids = stepIDs(was)
				}
				edit := editOf(pick, before, config.View([]byte(was), dir).Steps, ids, value)
				got, err := config.ApplyOpsConfirmed([]byte(text), now.Data, now.Table, edit.ops, dir, confirmed)
				if err != nil {
					// The last is of an edit that was made and has no text.
					if !refusal(err) || strings.HasSuffix(err.Error(), "the draft cannot be written") || notThere.MatchString(err.Error()) && !strings.Contains(was, "${") {
						t.Errorf("%+v is refused with %T: %v\nin %q", edit.ops, err, err, was)
					}
					continue
				}
				if n := len(config.StepNodes(got.Data)); n != len(got.Table.Steps) {
					t.Fatalf("%+v: %d steps, and %d in their table\nwas %q\nis  %q", edit.ops, n, len(got.Table.Steps), was, got.Data)
				}
				if strings.Contains(value, "${") {
					// What the text of a reference is read as is for the tests of references.
					return
				}
				after, err := loads(string(got.Data))
				if err != nil {
					t.Fatalf("%+v: the file cannot be read: %v\nwas %q\nis  %q", edit.ops, err, was, got.Data)
				}
				if want, have := withoutEmpty(edit.want), withoutEmpty(after); !reflect.DeepEqual(want, have) {
					t.Fatalf("%+v: read as\n%v\nnot\n%v\nwas %q\nis  %q", edit.ops, have, want, was, got.Data)
				}
				now, before = got, after
			}
		})
	})
}
