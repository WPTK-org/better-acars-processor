package config_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

func opsIn(t *testing.T, dir, running, text string) error {
	t.Helper()
	_, err := config.ApplyOps([]byte(running), nil, nil, ops(t, text), dir)
	return err
}

// A file: secret and a path setting that name a file outside the config folder
// are refused, and the answer names the setting and says nothing of the system.
func TestConfineFileAndPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFINE_OUTSIDE", t.TempDir())
	t.Setenv("CONFINE_FILE", "file:"+filepath.ToSlash(filepath.Join(t.TempDir(), "x")))
	const running = "Steps:\n  - Send:\n      Discord: {URL: \"http://discord.invalid/\"}\n      JSONLines: {Path: lines.jsonl}\n"
	for name, tc := range map[string]struct{ op, setting string }{
		"up":       {`{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"file:../../x"}`, "Steps[0].Send.Discord.URL"},
		"drive":    {`{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"file:C:/Windows/win.ini"}`, "Steps[0].Send.Discord.URL"},
		"absolute": {`{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"file:/etc/passwd"}`, "Steps[0].Send.Discord.URL"},
		"jsonl":    {`{"op":"set","path":["Steps",0,"Send","JSONLines","Path"],"value":"/etc/x"}`, "Steps[0].Send.JSONLines.Path"},
		"jsonlUp":  {`{"op":"set","path":["Steps",0,"Send","JSONLines","Path"],"value":"../lines.jsonl"}`, "Steps[0].Send.JSONLines.Path"},
		"inStep":   {`{"op":"insertStep","index":1,"step":{"Send":{"JSONLines":{"Path":"/etc/x"}}}}`, "Steps[1].Send.JSONLines.Path"},
		"inYAML":   {`{"op":"setStepYAML","index":0,"yaml":"Send:\n  Discord:\n    URL: file:/etc/passwd\n"}`, "Steps[0].Send.Discord.URL"},
		"inItem":   {`{"op":"insertItem","path":["Steps",0,"Send","Webhook","Headers"],"index":0,"value":{"Name":"A","Value":"file:/etc/passwd"}}`, "Steps[0].Send.Webhook.Headers[0].Value"},
		// A reference is judged by what it stands for, as the loader reads it.
		"refPath":      {`{"op":"set","path":["Steps",0,"Send","JSONLines","Path"],"value":"/etc/cron.d/x${NOPE}"}`, "Steps[0].Send.JSONLines.Path"},
		"refPathEmpty": {`{"op":"set","path":["Steps",0,"Send","JSONLines","Path"],"value":"/etc/x${X:-}"}`, "Steps[0].Send.JSONLines.Path"},
		"refFile":      {`{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"file:/etc/shadow${NOPE}"}`, "Steps[0].Send.Discord.URL"},
		"refDefault":   {`{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"file:${U:-/etc/shadow}"}`, "Steps[0].Send.Discord.URL"},
		"refShare":     {`{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"file:\\\\attacker\\share\\x${NOPE}"}`, "Steps[0].Send.Discord.URL"},
		"refHome":      {`{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"file:${CONFINE_OUTSIDE}/x"}`, "Steps[0].Send.Discord.URL"},
		"refMakesFile": {`{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"${CONFINE_FILE}"}`, "Steps[0].Send.Discord.URL"},
		"share":        {`{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"file://server/share/x"}`, "Steps[0].Send.Discord.URL"},
		"deviceInStep": {`{"op":"insertStep","index":1,"step":{"Send":{"JSONLines":{"Path":"\\\\.\\pipe\\x"}}}}`, "Steps[1].Send.JSONLines.Path"},
	} {
		t.Run(name, func(t *testing.T) {
			err := opsIn(t, dir, running, "["+tc.op+"]")
			var outside *config.OutsideError
			if !errors.As(err, &outside) {
				t.Fatalf("error %T: %v", err, err)
			}
			if got := outside.Error(); !strings.Contains(got, tc.setting) || strings.Contains(strings.ToLower(got), "no such file") || strings.Contains(got, dir) {
				t.Errorf("message %q", got)
			}
		})
	}
	// What is inside is accepted: a path in the folder, in a folder below it, and one that is not there
	// yet. A file: or ${NAME} value is not written through the API at all: it is
	// inside the folder, and still a reference.
	for _, value := range []string{"file:hook.txt", "file:secrets/new/hook.txt", "file:/run/secrets/hook", "${HOOK}"} {
		err := opsIn(t, dir, running, `[{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"`+value+`"}]`)
		var ref *config.ReferenceError
		if !errors.As(err, &ref) {
			t.Errorf("%s: %T %v", value, err, err)
		}
	}
	for _, op := range []string{
		`{"op":"set","path":["Steps",0,"Send","JSONLines","Path"],"value":"` + filepath.ToSlash(filepath.Join(dir, "out", "lines.jsonl")) + `"}`,
		`{"op":"set","path":["Steps",0,"Send","JSONLines","Path"],"value":"lines.jsonl"}`,
	} {
		if err := opsIn(t, dir, running, "["+op+"]"); err != nil {
			t.Errorf("%s: %v", op, err)
		}
	}
	// A value the running file already holds is left alone, wherever it points.
	held := "Steps:\n  - Send:\n      JSONLines: {Path: /var/log/lines.jsonl}\n"
	if err := opsIn(t, dir, held, `[{"op":"set","path":["Steps",0,"Send","JSONLines","Path"],"value":"/var/log/lines.jsonl"},{"op":"insertStep","index":1,"step":{"Send":{"JSONLines":{"Path":"/var/log/lines.jsonl"}}}}]`); err != nil {
		t.Errorf("a value of the running file: %v", err)
	}
}

// linkDir makes link lead to the folder target: a symbolic link, or on Windows,
// where that takes a privilege a person may not have, a junction. It skips the
// test where neither can be made.
func linkDir(t *testing.T, link, target string) {
	t.Helper()
	err := os.Symlink(target, link)
	if err != nil && runtime.GOOS == "windows" {
		err = exec.Command("cmd", "/c", "mklink", "/J", link, target).Run()
	}
	if err != nil {
		t.Skipf("no links here: %v", err)
	}
}

// A link inside the folder that leads out of it is outside.
func TestConfineFollowsLinks(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	linkDir(t, filepath.Join(dir, "link"), outside)
	err := opsIn(t, dir, "Steps:\n  - Send:\n      Discord: {URL: \"http://discord.invalid/\"}\n", `[{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"file:link/hook.txt"}]`)
	var out *config.OutsideError
	if !errors.As(err, &out) {
		t.Errorf("error %T: %v", err, err)
	}
}

// A drive path is outside on every system, not only on Windows.
func TestConfineDrivePathEverywhere(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a drive is a place on Windows")
	}
	err := opsIn(t, t.TempDir(), "", `[{"op":"set","path":["ACARSProcessorSettings","Database","SQLiteDatabasePath"],"value":"D:\\data\\x.db"}]`)
	var out *config.OutsideError
	if !errors.As(err, &out) {
		t.Errorf("error %T: %v", err, err)
	}
}

// What a client may send is limited: 100 ops, 64 KiB of step YAML with no anchors or
// aliases, a draft of 1 MiB.
func TestClientYAMLLimits(t *testing.T) {
	dir := t.TempDir()
	many := make([]string, config.MaxOps+1)
	for i := range many {
		many[i] = `{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"warn"}`
	}
	err := opsIn(t, dir, threeSteps, "["+strings.Join(many, ",")+"]")
	var op *config.OpError
	if !errors.As(err, &op) || !strings.Contains(op.Message, "at most 100 ops") {
		t.Errorf("101 ops: %T %v", err, err)
	}
	if err := opsIn(t, dir, threeSteps, "["+strings.Join(many[:config.MaxOps], ",")+"]"); err != nil {
		t.Errorf("100 ops: %v", err)
	}
	// The step YAML is exactly 64 KiB at most: 65536 bytes are taken and 65537 are not.
	const filter = "Filter: {}\n"
	stepOf := func(size int) string {
		comment := strings.Repeat("x", size-len(filter)-3)
		return `[{"op":"setStepYAML","index":0,"yaml":"# ` + comment + `\n` + strings.TrimSuffix(filter, "\n") + `\n"}]`
	}
	if err := opsIn(t, dir, threeSteps, stepOf(config.MaxStepYAML)); err != nil {
		t.Errorf("65536 bytes: %v", err)
	}
	var limit *config.LimitError
	err = opsIn(t, dir, threeSteps, stepOf(config.MaxStepYAML+1))
	if !errors.As(err, &limit) || !strings.Contains(limit.Message, "64 KiB") {
		t.Errorf("65537 bytes: %T %v", err, err)
	}
	for name, text := range map[string]string{
		"anchor":      "Filter: &f\n  Builtin: {StationID: A}\n",
		"alias":       "Filter:\n  Builtin: &b {StationID: A}\nSend:\n  Discord: *b\n",
		"notMapping":  "- a\n- b\n",
		"badYAML":     "Filter: [\n",
		"twoDocument": "Filter: {}\n---\nSend: {}\n",
	} {
		t.Run(name, func(t *testing.T) {
			var yamlErr *config.YAMLError
			encoded := strings.ReplaceAll(strings.ReplaceAll(text, "\n", `\n`), `"`, `\"`)
			err := opsIn(t, dir, threeSteps, `[{"op":"setStepYAML","index":0,"yaml":"`+encoded+`"}]`)
			if !errors.As(err, &yamlErr) || yamlErr.Line == 0 && name != "twoDocument" {
				t.Errorf("%T %+v", err, err)
			}
		})
	}
	// A draft over 1 MiB is refused.
	big := strings.Repeat("a", 60<<10)
	var steps []string
	for range 20 {
		steps = append(steps, `{"op":"insertStep","index":0,"step":{"Filter":{"Builtin":{"StationID":"`+big+`"}}}}`)
	}
	err = opsIn(t, dir, threeSteps, "["+strings.Join(steps, ",")+"]")
	if !errors.As(err, &limit) || !strings.Contains(limit.Message, "1 MiB") {
		t.Errorf("a draft over 1 MiB: %T %v", err, err)
	}
}

// A value the running file holds is left alone where it is, and nowhere else: a
// path the file has for the database is not a path for a file of lines.
func TestConfineHeldValueIsForItsSetting(t *testing.T) {
	dir := t.TempDir()
	const held = "ACARSProcessorSettings:\n  Database:\n    SQLiteDatabasePath: /var/db/messages.db\nSteps:\n  - Send:\n      JSONLines: {Path: /var/log/lines.jsonl}\n"
	if err := opsIn(t, dir, held, `[{"op":"set","path":["ACARSProcessorSettings","Database","SQLiteDatabasePath"],"value":"/var/db/messages.db"}]`); err != nil {
		t.Errorf("the held value in its own place: %v", err)
	}
	err := opsIn(t, dir, held, `[{"op":"set","path":["Steps",0,"Send","JSONLines","Path"],"value":"/var/db/messages.db"}]`)
	var out *config.OutsideError
	if !errors.As(err, &out) {
		t.Errorf("the database path as a file of lines: %T %v", err, err)
	}
}

// YAML a client writes cannot bring in a value the check does not see: a merge
// key and a tag that is not text are refused.
func TestStepYAMLRefusesWhatHidesAValue(t *testing.T) {
	dir := t.TempDir()
	const running = "Steps:\n  - Send:\n      JSONLines: {Path: lines.jsonl}\n"
	for name, text := range map[string]string{
		"merge":   "Send:\n  JSONLines:\n    <<: {Path: /etc/cron.d/x}\n",
		"binary":  "Send:\n  JSONLines:\n    Path: !!binary L2V0Yy9jcm9uLmQveA==\n",
		"set":     "Send:\n  JSONLines: !!set {Path}\n",
		"custom":  "Send:\n  JSONLines:\n    Path: !secret x\n",
		"mergeIn": "Send:\n  Webhook:\n    Headers:\n      - <<: {Name: A, Value: file:/etc/passwd}\n",
	} {
		t.Run(name, func(t *testing.T) {
			encoded := strings.ReplaceAll(strings.ReplaceAll(text, "\n", `\n`), `"`, `\"`)
			err := opsIn(t, dir, running, `[{"op":"setStepYAML","index":0,"yaml":"`+encoded+`"}]`)
			var yamlErr *config.YAMLError
			if !errors.As(err, &yamlErr) || yamlErr.Line == 0 {
				t.Errorf("%T %v", err, err)
			}
		})
	}
	// A key in a set op that is called << is refused: it would be written as a merge.
	_, err := config.ApplyOps([]byte(running), nil, nil, ops(t, `[{"op":"set","path":["Steps",0,"Send","JSONLines"],"value":{"<<":{"Path":"/etc/cron.d/x"},"Path":"lines.jsonl"}}]`), dir)
	var op *config.OpError
	if !errors.As(err, &op) {
		t.Errorf("a key called <<: %T %v", err, err)
	}
}

// The loader expands the whole text at once, so a ${ that one value opens is
// closed by a } in a later value. A request that makes the file read other than
// each value says is refused.
func TestConfineValuesThatRunTogether(t *testing.T) {
	const running = "Steps:\n  - Send:\n      Discord: {URL: \"http://discord.invalid/\"}\n  - Send:\n      Discord: {URL: \"http://discord.invalid/2\"}\n"
	for name, text := range map[string]string{
		"twoOps": `[{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"x${NOPE:-"},` +
			`{"op":"set","path":["Steps",1,"Send","Discord","URL"],"value":"file:}\\\\attacker\\share\\x"}]`,
		"pathOps": `[{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"x${NOPE:-"},` +
			`{"op":"set","path":["Steps",1,"Send","JSONLines","Path"],"value":"}/etc/cron.d/x"}]`,
		"commentOpener": `[{"op":"setStepYAML","index":0,"yaml":"# ${NOPE:-\nSend:\n  Discord:\n    URL: file:}\\\\attacker\\share\\x\n"}]`,
	} {
		t.Run(name, func(t *testing.T) {
			err := opsIn(t, t.TempDir(), running, text)
			// Each value that opens a ${ is a reference on its own, so it is refused as one.
			var bad *config.ReferenceError
			if !errors.As(err, &bad) {
				t.Fatalf("error %T: %v", err, err)
			}
			// With the password it is not, and what the file would be read as counts.
			_, err = config.ApplyOpsConfirmed([]byte(running), nil, nil, ops(t, text), t.TempDir(), true)
			var refused *config.OpError
			if !errors.As(err, &refused) || !strings.Contains(refused.Message, "runs on into other text") {
				t.Fatalf("with the password: error %T: %v", err, err)
			}
		})
	}
	// A } in a value is fine.
	if err := opsIn(t, t.TempDir(), running, `[{"op":"set","path":["Steps",1,"Send","Discord","URL"],"value":"a}b"}]`); err != nil {
		t.Errorf("%v", err)
	}
}

// A file whose variable holds more than one value reads otherwise than it is written
// already, and is still edited.
func TestFileThatReadsAnotherWayIsEdited(t *testing.T) {
	t.Setenv("BAP_TEST_LABELS", "[H1, 5Z]")
	const running = "ACARSProcessorSettings:\n  LogLevel: info\nSteps:\n  - Filter:\n      Builtin:\n        Labels: ${BAP_TEST_LABELS}\n"
	got := edit(t, running, "", nil, quieter)
	if want := strings.Replace(running, "info", "debug", 1); string(got.Data) != want {
		t.Errorf("got\n%s", got.Data)
	}
	c, _, err := load(t, string(got.Data))
	if err != nil {
		t.Fatal(err)
	}
	if labels := c.Steps[0].Filter.Builtin.Labels; !slices.Equal(labels, []string{"H1", "5Z"}) {
		t.Errorf("the program is given %q", labels)
	}
}
