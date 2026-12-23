package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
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
	// What is inside is accepted: a file in the folder, in a folder below it, one that is not there
	// yet, /run/secrets, a reference to a variable, and a value the running file has already.
	for _, op := range []string{
		`{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"file:hook.txt"}`,
		`{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"file:secrets/new/hook.txt"}`,
		`{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"file:/run/secrets/hook"}`,
		`{"op":"set","path":["Steps",0,"Send","Discord","URL"],"value":"${HOOK}"}`,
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

// A link inside the folder that leads out of it is outside.
func TestConfineFollowsLinks(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Skipf("no links here: %v", err)
	}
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
	if !errors.As(err, &op) {
		t.Errorf("101 ops: %T %v", err, err)
	}
	if err := opsIn(t, dir, threeSteps, "["+strings.Join(many[:config.MaxOps], ",")+"]"); err != nil {
		t.Errorf("100 ops: %v", err)
	}
	var limit *config.LimitError
	err = opsIn(t, dir, threeSteps, `[{"op":"setStepYAML","index":0,"yaml":"# `+strings.Repeat("x", 65<<10)+`\nFilter: {}\n"}]`)
	if !errors.As(err, &limit) {
		t.Errorf("65 KiB: %T %v", err, err)
	}
	// 64 KiB is allowed.
	if err := opsIn(t, dir, threeSteps, `[{"op":"setStepYAML","index":0,"yaml":"# `+strings.Repeat("x", 60<<10)+`\nFilter: {}\n"}]`); err != nil {
		t.Errorf("60 KiB: %v", err)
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
	if !errors.As(err, &limit) {
		t.Errorf("a draft over 1 MiB: %T %v", err, err)
	}
}
