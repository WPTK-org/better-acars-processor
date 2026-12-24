package config

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"gopkg.in/yaml.v3"
)

// pathDecisions says, for every setting that names a file or a folder on this
// machine, what the program does with it. Every one is held to the same rule: it
// may not name, or lie under, one of the program's own files (ownfiles.go).
//
//	written: the program creates, appends to or replaces the file; the setting
//	         carries the writes:"true" tag, and a request may not make the
//	         program write to a file that exists (ExistsError, in checkWrites)
//	read:    the program reads the file, or looks for it
//	folder:  the program makes files in the folder
//
// read and folder are not told apart by any code: the word says what a person
// who adds a setting decided, and is documentation. Only written has a rule of
// its own, which TestEveryPathSettingIsDecided ties to the tag.
var pathDecisions = map[string]string{
	"annotators.FAAAnnotator.File":           "read",
	"annotators.GroundStationAnnotator.File": "read",
	"annotators.WatchlistAnnotator.Path":     "read",
	// CacheFile makes the program write <stem>-<mark of the URL><ext> and the ETag
	// beside it (WatchlistAnnotator.Written), never the name given: the file that
	// is written is the one a request is judged by (writeTargets), with the URL.
	"annotators.WatchlistAnnotator.CacheFile":              "written",
	"core.ACARSProcessorSettings.PublicKillSwitchFile":     "read",
	"core.ACARSProcessorSettings.ReferenceDataDirectory":   "folder",
	"core.ACARSProcessorDatabaseConfig.SQLiteDatabasePath": "written",
	"receivers.JSONLinesReceiver.Path":                     "written",
	"core.LLMEndpoint.APIKeyFile":                          "read",
	"core.LLMAnthropic.IdentityTokenFile":                  "read",
	"core.LLMOpenAI.SubjectTokenFile":                      "read",
	"core.LLMAzure.CertificateFile":                        "read",
	"core.LLMAzure.FederatedTokenFile":                     "read",
	"core.LLMGoogle.CredentialsFile":                       "read",
}

// pathSetting is a setting that names a file, with a path to it in a config.
type pathSetting struct {
	key  string
	path []any
	// writes is the writes tag of the setting.
	writes bool
}

// pathSettings finds every path setting of the config by reflection, with a path
// that leads to it: a list is entered at its first item.
func pathSettings() (found []pathSetting) {
	var walk func(t reflect.Type, where string, path []any, depth int)
	walk = func(t reflect.Type, where string, path []any, depth int) {
		if depth > 12 {
			return
		}
		t = item(t)
		if t.Kind() != reflect.Struct {
			return
		}
		where = typeKey(t, where)
		for _, m := range members(t, where) {
			at := append(slicesClip(path), m.Name)
			if m.Field.Tag.Get("path") == "true" {
				if m.Field.Type.Kind() == reflect.String {
					found = append(found, pathSetting{m.key(), at, m.Field.Tag.Get("writes") == "true"})
				}
				continue
			}
			ft := m.Field.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Slice {
				at = append(slicesClip(at), 0)
			}
			walk(m.Field.Type, m.child(), at, depth+1)
		}
	}
	walk(reflect.TypeFor[Config](), "", nil, 0)
	return found
}

// configWith is a config that holds value at path.
func configWith(t *testing.T, path []any, value string) []byte {
	t.Helper()
	var node any = value
	for i := len(path) - 1; i >= 0; i-- {
		switch p := path[i].(type) {
		case int:
			node = []any{node}
		case string:
			node = map[string]any{p: node}
		}
	}
	data, err := yaml.Marshal(node)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// ownLayout makes a config folder with the program's own files in it and says
// where the config file is. The config file has a name of its own, which is not
// config.yaml.
func ownLayout(t *testing.T) (dir string, own []string) {
	t.Helper()
	dir = t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(dir, "settings.yaml")
	own = []string{
		"settings.yaml", "settings.draft.yaml", "settings.previous.yaml",
		AuthFileName, SetupCodeFileName, core.SignInFile, core.SignInFile + ".lock",
		RecordingFolder, RecordingFolder + "/high-water", RecordingFolder + "/raw-000000000001.jsonl", RecordingFolder + "/sub/x",
		ProbePrefix + "123456", ".settings.yaml.123456.tmp", "." + AuthFileName + ".42.tmp", ".settings.draft.yaml.7.tmp",
		"." + core.SignInFile + ".123456.tmp",
	}
	for _, name := range own {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(name, "sub/") || name == RecordingFolder {
			continue
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, own
}

// A setting that names a file nobody decided what the program does with fails
// here: it is refused by name in the check and in every op, and the table makes
// the person who adds it think about which of the three it is.
func TestEveryPathSettingIsDecided(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range pathSettings() {
		seen[s.key] = true
		if s.writes != (pathDecisions[s.key] == "written") {
			t.Errorf("%s is decided as %q and its writes tag is %v: a setting the program writes to carries writes:\"true\", and no other does", s.key, pathDecisions[s.key], s.writes)
		}
		switch pathDecisions[s.key] {
		case "written", "read", "folder":
		case "":
			t.Errorf("%s is a path setting that nobody decided: add it to pathDecisions in internal/config/ownfiles_internal_test.go as written (the program creates or replaces the file), read, or folder (the program makes files in it). The program refuses every path setting that names one of its own files, and this test proves it for the one you add", s.key)
		default:
			t.Errorf("%s: %q is not written, read or folder", s.key, pathDecisions[s.key])
		}
	}
	for key := range pathDecisions {
		if !seen[key] {
			t.Errorf("%s is decided and is not a path setting: take it out of pathDecisions", key)
		}
	}
}

// ownError is what the check says of setting, if it says the setting names an own file.
func checkSays(t *testing.T, data []byte, dir string) string {
	t.Helper()
	_, _, err := Parse(data, dir, Options{Sandbox: true})
	if err == nil {
		return ""
	}
	var lines []string
	for line := range strings.SplitSeq(err.Error(), "\n") {
		if strings.HasSuffix(line, OwnFileMessage) {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// opSays is what a set op of value at path says when the sender has proved who they are.
func opSays(t *testing.T, path []any, value, dir string) (own bool, err error) {
	t.Helper()
	running := configWith(t, path, "beside.txt")
	_, err = ApplyOpsConfirmed(running, nil, nil, []Op{{Op: "set", Path: path, Value: value}}, dir, true)
	var outside *OutsideError
	return errors.As(err, &outside) && outside.Own, err
}

// Each of the program's own files is refused through every setting that names a
// file, by the config check and by a draft op, and a file beside them is not.
func TestOwnFilesAreNoPathSetting(t *testing.T) {
	dir, own := ownLayout(t)
	settings := pathSettings()
	if len(settings) < 10 {
		t.Fatalf("only %d path settings found", len(settings))
	}
	for _, s := range settings {
		t.Run(s.key, func(t *testing.T) {
			t.Parallel()
			for _, name := range own {
				value := filepath.Join(dir, filepath.FromSlash(name))
				if line := checkSays(t, configWith(t, s.path, value), dir); !strings.HasPrefix(line, settingWords(s.path)+": ") {
					t.Errorf("the check does not refuse %s: %q", name, line)
				}
				if isOwn, err := opSays(t, s.path, value, dir); !isOwn {
					t.Errorf("the op does not refuse %s: %v", name, err)
				}
			}
			for _, name := range []string{"messages.jsonl", "auth.jsonl", "auth.json.bak", "settings.yml", "recording2/x", "recorded", "sub/auth.json", ".bap-probe", ".bap-probe2.tmp", ".other.123.tmp", "signin.json.tmp", ".signin.jsonx.1.tmp"} {
				value := filepath.Join(dir, filepath.FromSlash(name))
				if line := checkSays(t, configWith(t, s.path, value), dir); line != "" {
					t.Errorf("the check refuses %s: %s", name, line)
				}
				if isOwn, err := opSays(t, s.path, value, dir); isOwn || err != nil {
					t.Errorf("the op refuses %s: %v", name, err)
				}
			}
		})
	}
}

// The same file named in the other ways a path can be written: relative to the
// folder, with dots, in another case, through a link, and the folder's files by
// their place under the recording folder.
func TestOwnFilesByOtherNames(t *testing.T) {
	dir, _ := ownLayout(t)
	// One setting of each kind the program has.
	var picked []pathSetting
	for _, s := range pathSettings() {
		switch s.key {
		case "receivers.JSONLinesReceiver.Path", "core.ACARSProcessorSettings.ReferenceDataDirectory", "core.LLMEndpoint.APIKeyFile":
			picked = append(picked, s)
		}
	}
	if len(picked) < 3 {
		t.Fatalf("found %d of the 3 settings", len(picked))
	}
	names := map[string]string{
		"relative":        "auth.json",
		"dot":             "./auth.json",
		"dots":            "sub/../auth.json",
		"deeper dots":     "recording/../recording/./high-water",
		"under recording": "recording/anything/at/all",
		"trailing":        "recording/",
		"config":          "settings.yaml",
		"draft by dots":   "x/../settings.draft.yaml",
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		names["other case"] = "AUTH.JSON"
		names["other case folder"] = "Recording/High-Water"
		names["other case config"] = "Settings.YAML"
		names["other case probe"] = ".BAP-PROBE-9"
	}
	for _, s := range picked {
		for label, name := range names {
			if line := checkSays(t, configWith(t, s.path, name), dir); line == "" {
				t.Errorf("%s: the check does not refuse %s (%s)", s.key, label, name)
			}
			if isOwn, err := opSays(t, s.path, name, dir); !isOwn {
				t.Errorf("%s: the op does not refuse %s (%s): %v", s.key, label, name, err)
			}
		}
	}
}

// makeLink makes link lead to target and says whether it could: a symbolic link,
// or on Windows, which keeps that for those with a privilege, a junction, which
// leads to a folder only.
func makeLink(t *testing.T, target, link string) bool {
	t.Helper()
	err := os.Symlink(target, link)
	if err != nil && runtime.GOOS == "windows" {
		if info, statErr := os.Stat(target); statErr == nil && info.IsDir() {
			err = exec.Command("cmd", "/c", "mklink", "/J", link, target).Run()
		}
	}
	if err != nil {
		t.Logf("no link here to %s: %v", filepath.Base(target), err)
	}
	return err == nil
}

// A link to one of the files is refused too, whether the file is there yet or not,
// and a link beside them to a file that is not one is let through.
func TestOwnFilesThroughALink(t *testing.T) {
	dir, _ := ownLayout(t)
	elsewhere := t.TempDir()
	if err := os.Remove(filepath.Join(dir, "settings.draft.yaml")); err != nil {
		t.Fatal(err)
	}
	// What each link is made to lead to, and what is named through it.
	type link struct{ label, target, name string }
	var links []link
	for label, target := range map[string]string{
		"to auth.json":            filepath.Join(dir, AuthFileName),
		"to the config":           filepath.Join(dir, "settings.yaml"),
		"to the recording":        filepath.Join(dir, RecordingFolder),
		"to a recorded":           filepath.Join(dir, RecordingFolder, "high-water"),
		"to a draft not yet made": filepath.Join(dir, "settings.draft.yaml"),
	} {
		links = append(links, link{label, target, "link-" + strings.ReplaceAll(label, " ", "-")})
	}
	made := 0
	check := func(label, value string) {
		for _, s := range pathSettings() {
			if s.key != "receivers.JSONLinesReceiver.Path" && s.key != "core.LLMEndpoint.APIKeyFile" {
				continue
			}
			if line := checkSays(t, configWith(t, s.path, value), dir); line == "" {
				t.Errorf("%s: the check does not refuse %s", s.key, label)
			}
			if isOwn, err := opSays(t, s.path, value, dir); !isOwn {
				t.Errorf("%s: the op does not refuse %s: %v", s.key, label, err)
			}
		}
	}
	for _, l := range links {
		name := filepath.Join(dir, l.name)
		if !makeLink(t, l.target, name) {
			continue
		}
		made++
		check("a link "+l.label, name)
		// A name under a link to the recording folder is under it.
		if l.label == "to the recording" {
			check("a file under a link to the recording folder", filepath.Join(name, "x"))
		}
	}
	// A link to the folder that holds them, named by its own name, and a chain of two.
	if makeLink(t, dir, filepath.Join(elsewhere, "dirlink")) {
		made++
		check("a file through a link to the config folder", filepath.Join(elsewhere, "dirlink", AuthFileName))
		check("a relative name through a link to the config folder", filepath.Join(elsewhere, "dirlink", "sub", "..", AuthFileName))
	}
	first := filepath.Join(dir, "hop-1")
	if makeLink(t, filepath.Join(dir, AuthFileName), first) && makeLink(t, first, filepath.Join(dir, "hop-2")) {
		made++
		check("a chain of two links", filepath.Join(dir, "hop-2"))
	}
	if made == 0 {
		// Without the privilege to make a link nothing was proved, which is no pass.
		if os.Getenv("CI") != "" {
			t.Fatal("no link could be made on a CI machine")
		}
		t.Skip("no link can be made here")
	}
	// A link to a file that is not one of them is no matter.
	other := filepath.Join(elsewhere, "x")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(dir, "plain-link")
	if !makeLink(t, other, plain) {
		return
	}
	for _, s := range pathSettings() {
		if s.key == "receivers.JSONLinesReceiver.Path" {
			if line := checkSays(t, configWith(t, s.path, plain), dir); line != "" {
				t.Errorf("the check refuses a link to another file: %s", line)
			}
		}
	}
}

// The words are the same everywhere and name no path of the machine.
func TestOwnFileWords(t *testing.T) {
	dir, _ := ownLayout(t)
	if OwnFileMessage != "This is one of the program's own files. Choose another file." {
		t.Errorf("the sentence changed: %q", OwnFileMessage)
	}
	line := checkSays(t, configWith(t, []any{"Steps", 0, "Send", "JSONLines", "Path"}, filepath.Join(dir, AuthFileName)), dir)
	if line != "Steps 1 Send JSONLines Path: "+OwnFileMessage {
		t.Errorf("the check line is %q", line)
	}
	own, opErr := opSays(t, []any{"Steps", 0, "Send", "JSONLines", "Path"}, filepath.Join(dir, AuthFileName), dir)
	var outside *OutsideError
	if !own || !errors.As(opErr, &outside) || outside.Error() != OwnFileMessage || pathText(outside.Path) != "Steps[0].Send.JSONLines.Path" {
		t.Fatalf("op: %v", opErr)
	}
	if strings.Contains(outside.Error(), dir) {
		t.Error("the answer names a path of the machine")
	}
}

// A path that is not one of them but is as long, or is a file in a folder by the
// same name beside the config, is accepted: the rule is the list, not a prefix.
func TestOwnFilesAreAList(t *testing.T) {
	dir, _ := ownLayout(t)
	for _, name := range []string{"auth.json.old", "recording.old/x", "xauth.json", "signin.jsonl", "setup-code.txt.bak"} {
		if isOwn, err := opSays(t, []any{"Steps", 0, "Send", "JSONLines", "Path"}, filepath.Join(dir, name), dir); isOwn || err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
	}
}
