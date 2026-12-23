package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// apiKey is a secret setting of a language model block.
var apiKey = []any{"Steps", 0, "Filter", "LLM", "APIKey"}

// opError is the error a set op of value at path gives, with the running config
// holding running there, for a request that did or did not prove who sent it.
func opError(t *testing.T, path []any, value, running, dir string, confirmed bool) error {
	t.Helper()
	_, err := ApplyOpsConfirmed(configWith(t, path, running), nil, nil, []Op{{Op: "set", Path: path, Value: value}}, dir, confirmed)
	return err
}

// wantOwn fails unless err says the value names one of the program's own files.
func wantOwn(t *testing.T, err error, what string) {
	t.Helper()
	var outside *OutsideError
	if !errors.As(err, &outside) || !outside.Own {
		t.Errorf("%s: not refused as an own file: %v", what, err)
	}
}

// A secret read from a file may not be read from one of the program's own files,
// with the password or without, by a draft op or by the check at load, whether the
// file is named by a relative name, a link or a second name for it.
func TestOwnFilesAsSecretFiles(t *testing.T) {
	dir, _ := ownLayout(t)
	if err := os.WriteFile(filepath.Join(dir, "neighbour.txt"), []byte("made-up-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The config file of this layout is settings.yaml; config.draft.yaml is a name
	// of the draft in a default layout and signin.json the sign-in file.
	for _, name := range []string{"auth.json", "signin.json", "settings.draft.yaml", "settings.yaml", "recording/high-water", "./auth.json", "sub/../auth.json"} {
		for _, confirmed := range []bool{false, true} {
			wantOwn(t, opError(t, apiKey, "file:"+name, "beside", dir, confirmed), "file:"+name)
		}
		// The check at load, which reads no file in a sandbox and must not read this one either.
		for _, sandbox := range []bool{true, false} {
			_, _, err := Parse(configWith(t, apiKey, "file:"+name), dir, Options{Sandbox: sandbox})
			if err == nil || !strings.Contains(err.Error(), "APIKey: "+OwnFileMessage) {
				t.Errorf("file:%s (sandbox %v): the check says %v", name, sandbox, err)
			}
		}
	}
	// A neighbour is let through, and a file outside the folder is refused as outside.
	if err := opError(t, apiKey, "file:neighbour.txt", "beside", dir, true); err != nil {
		t.Errorf("a neighbour is refused: %v", err)
	}
	if _, _, err := Parse(configWith(t, apiKey, "file:neighbour.txt"), dir, Options{}); err != nil && strings.Contains(err.Error(), OwnFileMessage) {
		t.Errorf("the check refuses a neighbour: %v", err)
	}
	for _, confirmed := range []bool{false, true} {
		err := opError(t, apiKey, "file:"+filepath.Join(t.TempDir(), "elsewhere.txt"), "beside", dir, confirmed)
		var outside *OutsideError
		if !errors.As(err, &outside) || outside.Own {
			t.Errorf("a file outside the folder (password %v): %v", confirmed, err)
		}
	}
	// The running file's own value is left alone, but only where it is not an own file.
	wantOwn(t, opError(t, apiKey, "file:auth.json", "file:auth.json", dir, false), "a running value that is an own file")
	// Through a link, and a second name for the file.
	link := filepath.Join(dir, "key-link")
	if makeLink(t, filepath.Join(dir, AuthFileName), link) {
		wantOwn(t, opError(t, apiKey, "file:key-link", "beside", dir, true), "a link")
	}
	second := filepath.Join(dir, "key-second-name")
	if err := os.Link(filepath.Join(dir, AuthFileName), second); err == nil {
		wantOwn(t, opError(t, apiKey, "file:key-second-name", "beside", dir, true), "a hard link")
	}
}

// The check at load refuses a secret that is read from an own file before it
// reads it, so that the content is in no value and in no line.
func TestOwnSecretFileIsNotRead(t *testing.T) {
	dir, _ := ownLayout(t)
	if err := os.WriteFile(filepath.Join(dir, AuthFileName), []byte("made-up-hash-to-keep-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, _, err := Parse(configWith(t, apiKey, "file:auth.json"), dir, Options{})
	if err == nil {
		t.Fatal("not refused")
	}
	if strings.Contains(err.Error(), "made-up-hash") || strings.Contains(loaded.Config.Steps[0].Filter.LLM.APIKey, "made-up-hash") {
		t.Error("the file was read")
	}
}

// A relative name is judged where the program opens it: beside the config and in
// the working folder.
func TestOwnFilesByRelativeNameFromTheWorkingFolder(t *testing.T) {
	dir, _ := ownLayout(t)
	parent, name := filepath.Dir(dir), filepath.Base(dir)
	written := []any{"Steps", 0, "Send", "JSONLines", "Path"}
	watchlist := []any{"Steps", 0, "Annotate", "Watchlist", "Path"}
	t.Chdir(parent)
	for label, value := range map[string]string{
		"by the folder's name":  name + "/auth.json",
		"the config":            name + "/settings.yaml",
		"under the recording":   name + "/recording/x",
		"through dots":          "./" + name + "/../" + name + "/auth.json",
		"the sign-in temporary": name + "/." + core.SignInFile + ".123456.tmp",
	} {
		for _, path := range [][]any{written, watchlist} {
			// Beside the config this is dir/<name>/auth.json, which is not an own file.
			if own, err := opSays(t, path, value, dir); !own {
				t.Errorf("%s: the op does not refuse %s: %v", label, value, err)
			}
			if line := checkSays(t, configWith(t, path, value), dir); line == "" {
				t.Errorf("%s: the check does not refuse %s", label, value)
			}
		}
	}
	// A file of the working folder that is not an own file is a neighbour.
	for _, path := range [][]any{written, watchlist} {
		value := name + "/messages.jsonl"
		if own, err := opSays(t, path, value, dir); own || err != nil {
			t.Errorf("the op refuses %s: %v", value, err)
		}
		if line := checkSays(t, configWith(t, path, value), dir); line != "" {
			t.Errorf("the check refuses %s: %s", value, line)
		}
	}
	// And from a folder inside the config folder.
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	if own, err := opSays(t, written, "../auth.json", dir); !own {
		t.Errorf("the op does not refuse ../auth.json from a folder in the config folder: %v", err)
	}
	if own, err := opSays(t, written, "auth.json", dir); !own {
		t.Errorf("the op does not refuse auth.json: %v", err)
	}
}

// existingFile makes a file in dir and gives its name.
func existingFile(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("made-up content"), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

// A setting the program writes to may not name a file that exists, unless the
// running config writes there already or the sender proved who they are.
func TestWrittenPathMayNotNameAnExistingFile(t *testing.T) {
	dir, _ := ownLayout(t)
	existingFile(t, dir, "credentials.txt")
	for _, s := range pathSettings() {
		written := pathDecisions[s.key] == "written"
		t.Run(settingWords(s.path)+" "+pathDecisions[s.key], func(t *testing.T) {
			if s.key == "annotators.WatchlistAnnotator.CacheFile" {
				t.Skip("it writes a name made of two settings: TestWatchlistDerivedFileMayNotExist")
			}
			// A database file is written only while the database is on, which a
			// request turns on after it names the file.
			enable := []Op(nil)
			if strings.HasSuffix(s.key, "SQLiteDatabasePath") {
				enable = setOps(databaseEnabled, true)
			}
			opError := func(t *testing.T, path []any, value, running, dir string, confirmed bool) error {
				_, err := ApplyOpsConfirmed(configWith(t, path, running), nil, nil, append([]Op{{Op: "set", Path: path, Value: value}}, enable...), dir, confirmed)
				return err
			}
			err := opError(t, s.path, "credentials.txt", "beside.txt", dir, false)
			var exists *ExistsError
			switch {
			case written && !errors.As(err, &exists):
				t.Fatalf("an existing neighbour is not refused: %v", err)
			case written:
				// The op is the one that made the program write the file (for a database,
				// the one that turns it on); the setting is the one that holds the name.
				if exists.Index != len(enable) || pathText(exists.Path) != pathText(s.path) || exists.Error() != "That file exists already. Enter your password to write to it, or choose a new name." {
					t.Errorf("the refusal is %+v: %v", exists, exists)
				}
			case err != nil && !errors.As(err, new(*ReferenceError)):
				// A key file is a reference, which asks for the password; that is not this rule.
				t.Fatalf("a setting the program does not write is refused: %v", err)
			}
			// With the password, and for a name that is not there yet, it stands.
			if err := opError(t, s.path, "credentials.txt", "beside.txt", dir, true); err != nil {
				t.Errorf("refused with the password: %v", err)
			}
			if err := opError(t, s.path, "new-name.txt", "beside.txt", dir, false); err != nil && !errors.As(err, new(*ReferenceError)) {
				t.Errorf("a new name is refused: %v", err)
			}
			// The value the running config has is left alone, where it writes to it.
			if enable != nil {
				if _, err := ApplyOpsConfirmed([]byte("ACARSProcessorSettings:\n  Database: {Enabled: true, SQLiteDatabasePath: credentials.txt}\n"), nil, nil, setOps(databasePath, "credentials.txt"), dir, false); err != nil {
					t.Errorf("the running value is refused: %v", err)
				}
				return
			}
			if err := opError(t, s.path, "credentials.txt", "credentials.txt", dir, false); err != nil && !errors.As(err, new(*ReferenceError)) {
				t.Errorf("the running value is refused: %v", err)
			}
		})
	}
}

// The same file reached by a link, by another way of writing it, and by the
// running config writing to it in another setting.
func TestWrittenPathExistsByOtherNames(t *testing.T) {
	dir, _ := ownLayout(t)
	existingFile(t, dir, "credentials.txt")
	path := []any{"Steps", 0, "Send", "JSONLines", "Path"}
	for label, value := range map[string]string{"dots": "sub/../credentials.txt", "dot": "./credentials.txt", "absolute": filepath.Join(dir, "credentials.txt")} {
		var exists *ExistsError
		if err := opError(t, path, value, "beside.txt", dir, false); !errors.As(err, &exists) {
			t.Errorf("%s: %v", label, err)
		}
	}
	link := filepath.Join(dir, "to-credentials")
	if makeLink(t, filepath.Join(dir, "credentials.txt"), link) {
		var exists *ExistsError
		if err := opError(t, path, "to-credentials", "beside.txt", dir, false); !errors.As(err, &exists) {
			t.Errorf("a link to an existing file: %v", err)
		}
	}
	// A link that leads nowhere is a file that is not there yet.
	dangling := filepath.Join(dir, "dangling")
	if makeLink(t, filepath.Join(dir, "not-made-yet"), dangling) {
		if err := opError(t, path, "dangling", "beside.txt", dir, false); err != nil {
			t.Errorf("a link to a file not there yet: %v", err)
		}
	}
	// The running config writes to the file in another kind of setting: the
	// other way of writing it is news (a JSON Lines file on the live database).
	step := ops2(`{"op":"insertStep","index":1,"step":{"Send":{"JSONLines":{"Path":"./credentials.txt"}}}}`)
	running := "ACARSProcessorSettings:\n  Database:\n    Enabled: true\n    SQLiteDatabasePath: credentials.txt\nSteps:\n  - Filter: {Builtin: {HasText: true}}\n"
	var exists *ExistsError
	if _, err := ApplyOpsConfirmed([]byte(running), nil, nil, step, dir, false); !errors.As(err, &exists) {
		t.Errorf("a JSON Lines path on the running database: %v", err)
	}
	if _, err := ApplyOpsConfirmed([]byte(running), nil, nil, step, dir, true); err != nil {
		t.Errorf("with the password: %v", err)
	}
	// The same kind of setting, in another place, is no news.
	same := "Steps:\n  - Send: {JSONLines: {Path: credentials.txt}}\n"
	if _, err := ApplyOpsConfirmed([]byte(same), nil, nil, step, dir, false); err != nil {
		t.Errorf("a file the running config writes the same way: %v", err)
	}
	// And not through a setting that only reads it.
	reading := "Steps:\n  - Annotate:\n      Watchlist: {Path: credentials.txt}\n"
	step = ops2(`{"op":"insertStep","index":1,"step":{"Send":{"JSONLines":{"Path":"credentials.txt"}}}}`)
	if _, err := ApplyOpsConfirmed([]byte(reading), nil, nil, step, dir, false); !errors.As(err, &exists) {
		t.Errorf("a file the running config only reads: %v", err)
	}
}

// A request that proved who sent it still gets the confinement, the own files and
// the limits. The file it confirmed stays confirmed in its draft: the next request
// that leaves it as it is passes, and one that names another existing file is asked.
func TestConfirmedRequestIsNotRemembered(t *testing.T) {
	dir, _ := ownLayout(t)
	existingFile(t, dir, "credentials.txt")
	existingFile(t, dir, "elsewhere.txt")
	path := []any{"Steps", 0, "Send", "JSONLines", "Path"}
	running := configWith(t, path, "beside.txt")
	set := func(value string, confirmed bool) (*Edit, error) {
		return ApplyOpsConfirmed(running, nil, nil, []Op{{Op: "set", Path: path, Value: value}}, dir, confirmed)
	}
	edit, err := set("credentials.txt", true)
	if err != nil {
		t.Fatal(err)
	}
	// The draft holds the confirmed file: a later request that leaves it as it is
	// passes; one that names another existing file is asked again.
	var exists *ExistsError
	if _, err := ApplyOpsConfirmed(running, edit.Data, edit.Table, []Op{{Op: "set", Path: path, Value: "credentials.txt"}}, dir, false); err != nil {
		t.Errorf("a later request that leaves the file as it is: %v", err)
	}
	if _, err := ApplyOpsConfirmed(running, edit.Data, edit.Table, []Op{{Op: "set", Path: path, Value: "elsewhere.txt"}}, dir, false); !errors.As(err, &exists) {
		t.Errorf("a later request naming another existing file: %v", err)
	}
	// And a reference to put there is refused at config level without it.
	if _, err := ApplyOpsConfirmed(running, edit.Data, edit.Table, []Op{{Op: "set", Path: apiKey, Value: "${FROM_ENV}"}}, dir, false); !errors.As(err, new(*ReferenceError)) {
		t.Errorf("a reference without the password: %v", err)
	}
	// With the password, an own file and a file outside the folder are refused still.
	wantOwn(t, errOf(set("auth.json", true)), "auth.json with the password")
	var outside *OutsideError
	if _, err := set(filepath.Join(t.TempDir(), "elsewhere.jsonl"), true); !errors.As(err, &outside) || outside.Own {
		t.Errorf("a file outside the folder with the password: %v", err)
	}
	// And the limit of the number of ops.
	many := make([]Op, MaxOps+1)
	for i := range many {
		many[i] = Op{Op: "set", Path: path, Value: "x.txt"}
	}
	if _, err := ApplyOpsConfirmed(running, nil, nil, many, dir, true); !errors.As(err, new(*OpError)) {
		t.Errorf("too many ops with the password: %v", err)
	}
}

// ops2 is one op, given as JSON.
func ops2(text string) []Op {
	var op Op
	if err := json.Unmarshal([]byte(text), &op); err != nil {
		panic(err)
	}
	return []Op{op}
}

func errOf(_ *Edit, err error) error { return err }

// The own list holds the temporary of the sign-in file, and not the names that
// only look like it.
func TestOwnFilesHoldTheSignInTemporary(t *testing.T) {
	dir, _ := ownLayout(t)
	for _, s := range pathSettings() {
		value := filepath.Join(dir, "."+core.SignInFile+".123456.tmp")
		if own, err := opSays(t, s.path, value, dir); !own {
			t.Errorf("%s: the op does not refuse the temporary: %v", s.key, err)
		}
		if line := checkSays(t, configWith(t, s.path, value), dir); line == "" {
			t.Errorf("%s: the check does not refuse the temporary", s.key)
		}
		for _, name := range []string{"signin.json.tmp", ".signin.jsonx.1.tmp", ".signin.json.1", "signin.json.123456.tmp"} {
			value := filepath.Join(dir, name)
			if own, err := opSays(t, s.path, value, dir); own || err != nil {
				t.Errorf("%s: the op refuses %s: %v", s.key, name, err)
			}
			if line := checkSays(t, configWith(t, s.path, value), dir); line != "" {
				t.Errorf("%s: the check refuses %s: %s", s.key, name, line)
			}
		}
	}
}

// The config file need not be in the config folder: its names, and the
// temporaries of writing it, are own files wherever it is.
func TestOwnFilesOfAConfigOutsideTheFolder(t *testing.T) {
	dir, _ := ownLayout(t)
	elsewhere := t.TempDir()
	if real, err := filepath.EvalSymlinks(elsewhere); err == nil {
		elsewhere = real
	}
	core.ConfigFilePath = filepath.Join(elsewhere, "bap.yaml")
	for _, name := range []string{"bap.yaml", "bap.draft.yaml", "bap.previous.yaml", ".bap.yaml.99.tmp", ".bap.draft.yaml.1.tmp", ".bap-probe-5"} {
		value := filepath.Join(elsewhere, name)
		for _, s := range pathSettings() {
			if own, err := opSays(t, s.path, value, dir); !own {
				t.Errorf("%s: the op does not refuse %s outside the folder: %v", s.key, name, err)
			}
			if line := checkSays(t, configWith(t, s.path, value), dir); line == "" {
				t.Errorf("%s: the check does not refuse %s outside the folder", s.key, name)
			}
		}
	}
	for _, name := range []string{"bap.yml", "other.yaml", "bap.yaml.old", ".other.yaml.1.tmp"} {
		value := filepath.Join(elsewhere, name)
		for _, s := range pathSettings() {
			if line := checkSays(t, configWith(t, s.path, value), dir); line != "" {
				t.Errorf("%s: the check refuses %s: %s", s.key, name, line)
			}
		}
	}
}

// A second name made with a hard link is the file, by the check and by an op, for
// every kind of setting and every kind of own file, and also when it is made after
// the list of the own files was.
func TestOwnFilesByHardLinkEverywhere(t *testing.T) {
	dir, _ := ownLayout(t)
	targets := []string{AuthFileName, "settings.yaml", SetupCodeFileName, RecordingFolder + "/high-water"}
	for _, kind := range []string{"written", "read", "folder"} {
		var path []any
		for _, s := range pathSettings() {
			if pathDecisions[s.key] == kind {
				path = s.path
				break
			}
		}
		for i, target := range targets {
			link := filepath.Join(dir, "second-name-"+kind+"-"+string(rune('a'+i)))
			if err := os.Link(filepath.Join(dir, filepath.FromSlash(target)), link); err != nil {
				t.Skipf("no hard links here: %v", err)
			}
			if line := checkSays(t, configWith(t, path, link), dir); line == "" {
				t.Errorf("%s: the check does not refuse a second name for %s", kind, target)
			}
			if own, err := opSays(t, path, link, dir); !own {
				t.Errorf("%s: the op does not refuse a second name for %s: %v", kind, target, err)
			}
		}
	}
	// The list was made before the second name was.
	early := ownFilesOf(dir)
	late := filepath.Join(dir, "second-name-late")
	if err := os.Link(filepath.Join(dir, AuthFileName), late); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	if !early.names(dir, late) {
		t.Error("a second name made after the list is not found")
	}
}

// Names that differ in case are the same file only where the system says so.
func TestOwnFilesInAnotherCaseWhereTheSystemKeepsCase(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("this system does not keep case")
	}
	dir, _ := ownLayout(t)
	for _, name := range []string{"AUTH.JSON", "Recording/High-Water", "Settings.YAML", ".BAP-PROBE-9"} {
		for _, s := range pathSettings() {
			value := filepath.Join(dir, name)
			if own, err := opSays(t, s.path, value, dir); own || err != nil {
				t.Errorf("%s: the op refuses %s: %v", s.key, name, err)
			}
		}
	}
}

// The check lines say, in plain words and in the same shape, which setting it is.
// They are written here by hand, not worked out from the code that makes them.
func TestOwnFileCheckLinesAreWords(t *testing.T) {
	dir, _ := ownLayout(t)
	pinned := map[string]string{
		"core.ACARSProcessorSettings.ReferenceDataDirectory":   "ReferenceDataDirectory: This is one of the program's own files. Choose another file.",
		"core.ACARSProcessorDatabaseConfig.SQLiteDatabasePath": "Database SQLiteDatabasePath: This is one of the program's own files. Choose another file.",
		"annotators.WatchlistAnnotator.CacheFile":              "Steps 1 Annotate Watchlist CacheFile: This is one of the program's own files. Choose another file.",
		"core.LLMAzure.CertificateFile":                        "Steps 1 Filter LLM Azure CertificateFile: This is one of the program's own files. Choose another file.",
		"receivers.JSONLinesReceiver.Path":                     "Steps 1 Send JSONLines Path: This is one of the program's own files. Choose another file.",
	}
	seen := map[string]bool{}
	for _, s := range pathSettings() {
		want, ok := pinned[s.key]
		if !ok || seen[s.key] {
			continue
		}
		seen[s.key] = true
		if got := checkSays(t, configWith(t, s.path, filepath.Join(dir, AuthFileName)), dir); got != want {
			t.Errorf("%s: the check says %q, not %q", s.key, got, want)
		}
	}
	if len(seen) != len(pinned) {
		t.Errorf("only %d of %d settings were found", len(seen), len(pinned))
	}
	// The second item of a list is counted from 1, and a digest's receiver is not a step.
	second := "Steps:\n  - Filter: {Builtin: {HasText: true}}\n  - Send:\n      JSONLines: {Path: '" + filepath.Join(dir, AuthFileName) + "'}\n"
	got := checkSays(t, []byte(second), dir)
	if got != "Steps 2 Send JSONLines Path: "+OwnFileMessage {
		t.Errorf("the second step: %q", got)
	}
	if line := settingWords([]any{"Digest", "Send", 0, "JSONLines", "Path"}); line != "Digest Send 1 JSONLines Path" {
		t.Errorf("a digest receiver: %q", line)
	}
}
