package app_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// lines is the lines of text that are not in other, and the lines of other that are not in text.
func changedLines(a, b string) (removed, added []string) {
	count := map[string]int{}
	for _, l := range strings.Split(a, "\n") {
		count[l]++
	}
	for _, l := range strings.Split(b, "\n") {
		if count[l] > 0 {
			count[l]--
		} else {
			added = append(added, l)
		}
	}
	for l, n := range count {
		for range n {
			removed = append(removed, l)
		}
	}
	return removed, added
}

// One edit in the page is one line in the file.
func TestDraftOpChangesOneLine(t *testing.T) {
	d := newDraftEnv(t, draftConfig)
	for _, ops := range []string{
		`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`,
		`[{"op":"set","path":["Steps",0,"Filter","Builtin","StationID"],"value":"TEST-2"}]`,
		`[{"op":"set","path":["Steps",1,"Send","Webhook","Headers",0,"Name"],"value":"X-Uno"}]`,
	} {
		d.ok(ops)
		removed, added := changedLines(d.running, d.draftText())
		if len(removed) != 1 || len(added) != 1 {
			t.Errorf("%s: removed %q, added %q", ops, removed, added)
		}
		wantStatus(t, d.do("DELETE", "/api/draft", "", ifMatch(revText(d.draftText()))), http.StatusNoContent)
	}
}

func ifMatch(rev string) reqOpt {
	return func(r *http.Request) { r.Header.Set("If-Match", rev) }
}

// A secret that a page cannot see is not sent to another address: the change is
// refused, says which values to enter again, and writes nothing.
func TestDraftSecretNeeded(t *testing.T) {
	d := newDraftEnv(t, draftConfig)
	w := d.ops(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"},{"op":"set","path":["Steps",1,"Send","Webhook","URL"],"value":"https://other.invalid/"}]`)
	wantStatus(t, w, 422)
	body := jsonBody(t, w)
	paths, _ := body["paths"].([]any)
	if body["error"] != "secret_needed" || body["index"] != float64(1) || len(paths) != 2 || body["message"] == nil {
		t.Errorf("answer %v", body)
	}
	if strings.Contains(w.Body.String(), "one-secret") || strings.Contains(w.Body.String(), "two-secret") {
		t.Errorf("the answer holds a secret: %s", w.Body)
	}
	if d.draftText() != "" {
		t.Error("a draft was written")
	}
	// With the values entered again it is made.
	d.ok(`[{"op":"set","path":["Steps",1,"Send","Webhook","URL"],"value":"https://other.invalid/"},{"op":"set","path":["Steps",1,"Send","Webhook","Headers",0,"Value"],"value":"new-one"},{"op":"set","path":["Steps",1,"Send","Webhook","Headers",1,"Value"],"value":"new-two"}]`)
}

// Reading the config does not remove a draft; a draft that differs only in a
// comment is a draft.
func TestDraftCommentOnlySurvivesAGet(t *testing.T) {
	d := newDraftEnv(t, draftConfig)
	text := strings.Replace(draftConfig, "# one", "# one, edited", 1)
	if err := os.WriteFile(d.file(), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	_, view := getConfig(t, d.e, d.cookie)
	if view["draft"] == nil {
		t.Errorf("no draft in %v", view)
	}
	if d.draftText() != text {
		t.Error("the draft file was removed or changed by reading")
	}
	// The same text as the running config is not one, and is still not removed by reading.
	d = newDraftEnv(t, draftConfig)
	if err := os.WriteFile(d.file(), []byte(draftConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	_, view = getConfig(t, d.e, d.cookie)
	if view["draft"] != nil || d.draftText() != draftConfig {
		t.Errorf("draft %v", view["draft"])
	}
}

// A draft file that is too large or cannot be read is not written over: ops are
// refused, the status says so, and discarding it clears that.
func TestDraftFileNotUsed(t *testing.T) {
	ops := `[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`
	t.Run("too large", func(t *testing.T) {
		d := newDraftEnv(t, draftConfig)
		big := draftConfig + "# " + strings.Repeat("x", 1<<20) + "\n"
		if err := os.WriteFile(d.file(), []byte(big), 0o600); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, d.opsAt(revText(draftConfig), ops), http.StatusRequestEntityTooLarge)
		if d.draftText() != big {
			t.Error("the file was written over")
		}
		if got := d.e.host.Status().Warnings; len(got) == 0 || !strings.Contains(strings.Join(got, " "), "larger than 1 MiB") {
			t.Errorf("warnings %v", got)
		}
		wantStatus(t, d.do("DELETE", "/api/draft", ""), http.StatusNoContent)
		if d.draftText() != "" {
			t.Error("the file is still there")
		}
		d.ok(ops)
		if got := strings.Join(d.e.host.Status().Warnings, " "); strings.Contains(got, "larger") {
			t.Errorf("warnings %v", got)
		}
	})
	t.Run("not a file", func(t *testing.T) {
		d := newDraftEnv(t, draftConfig)
		if err := os.Mkdir(d.file(), 0o700); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, d.opsAt(revText(draftConfig), ops), http.StatusConflict)
		if got := strings.Join(d.e.host.Status().Warnings, " "); !strings.Contains(got, "cannot be read") {
			t.Errorf("warnings %v", got)
		}
		wantStatus(t, d.do("DELETE", "/api/draft", ""), http.StatusNoContent)
		d.ok(ops)
	})
}

// A check line says where a value came from, not what it is.
func TestDraftCheckHidesEnvironmentValues(t *testing.T) {
	t.Setenv("BAP_TEST_ZONE", "Canary/From-The-Environment")
	// The file reads the zone from the variable (a session cannot write that), and a change is made beside it.
	d := newDraftEnv(t, withZone(draftConfig, "${BAP_TEST_ZONE}"))
	draft := d.ok(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`)
	check := draft["check"].(map[string]any)
	all := strings.Join(toStrings(check["lines"]), "\n")
	if strings.Contains(all, "Canary") || check["ok"] != false {
		t.Errorf("check %v", check)
	}
	if !strings.Contains(all, "Timezone") {
		t.Errorf("the check lines do not name the setting:\n%s", all)
	}
	if body := d.do("POST", "/api/draft/check", "{}").Body.String(); strings.Contains(body, "Canary") {
		t.Errorf("the check route holds the value: %s", body)
	}
}

// A transform of a variable, or a value that a message writes escaped, does not
// get the value into a check line either: no value of the environment is read.
func TestDraftCheckHidesTransformedEnvironmentValues(t *testing.T) {
	t.Setenv("BAP_TEST_KEY", `Canary-Key\With"Odd-Ünicode`)
	for _, ref := range []string{"${BAP_TEST_KEY:1}", "${BAP_TEST_KEY:0:8}", "${BAP_TEST_KEY,,}", "${BAP_TEST_KEY^^}", "${BAP_TEST_KEY/a/b}", "${BAP_TEST_KEY}"} {
		d := newDraftEnv(t, withZone(draftConfig, ref))
		draft := d.ok(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`)
		all := strings.Join(toStrings(draft["check"].(map[string]any)["lines"]), "\n")
		for _, leak := range []string{"anary", "ANARY", "Canary", "Odd", "dd-", "ODD"} {
			if strings.Contains(all, leak) {
				t.Errorf("%s: the check lines hold %q:\n%s", ref, leak, all)
			}
		}
		if body := d.do("GET", "/api/config", "").Body.String(); strings.Contains(body, "anary") || strings.Contains(body, "ANARY") {
			t.Errorf("%s: GET /api/config holds the value: %s", ref, body)
		}
	}
}

// withZone is the config with its Timezone read from the reference.
func withZone(text, ref string) string {
	return strings.Replace(text, "  LogLevel: warn # kept\n", "  LogLevel: warn # kept\n  Timezone: \""+ref+"\"\n", 1)
}

func toStrings(v any) (out []string) {
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

// A draft with an option that is not allowed is a draft with a view and a check that fails.
func TestDraftWithABadOptionHasAnEffectiveView(t *testing.T) {
	d := newDraftEnv(t, draftConfig)
	draft := d.ok(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"loud"}]`)
	if draft["effective"] == nil {
		t.Error("no effective view")
	}
	if check := draft["check"].(map[string]any); check["ok"] != false {
		t.Errorf("check %v", check)
	}
}

// The folder warning goes when the access is taken away: it is looked at again.
func TestFolderWarningIsLookedAtAgain(t *testing.T) {
	defer app.UseProbeEvery(time.Millisecond)()
	readable := true
	defer app.UseUsersCanRead(func(string) bool { return readable })()
	d := newDraftEnv(t, draftConfig)
	if got := d.e.host.Status().Warnings; len(got) != 1 {
		t.Fatalf("warnings %v", got)
	}
	readable = false
	time.Sleep(20 * time.Millisecond)
	if got := d.e.host.Status().Warnings; len(got) != 0 {
		t.Errorf("warnings %v", got)
	}
}

// The change is announced whichever route saw it first: one that has no use for
// the news must not lose it.
func TestDraftChangedOnDiskIsAnnouncedAfterAnotherRoute(t *testing.T) {
	for _, first := range []string{"GET /api/replay", "POST /api/draft/check"} {
		t.Run(first, func(t *testing.T) {
			d := newDraftEnv(t, applyConfig)
			t.Cleanup(d.e.host.Close)
			d.ok(setDebug)
			edited := strings.Replace(d.draftText(), "TEST-1", "TEST-222", 1)
			if err := os.WriteFile(d.file(), []byte(edited), 0o600); err != nil {
				t.Fatal(err)
			}
			method, path, _ := strings.Cut(first, " ")
			wantStatus(t, d.do(method, path, "{}"), http.StatusOK)
			// The preview is made again for each draft that is announced.
			if p, ok := d.e.host.Status().Preview.(*app.PreviewStatus); !ok || p.DraftRev != revText(edited) {
				t.Errorf("the preview is of %+v, the file is %s", p, revText(edited))
			}
		})
	}
}

// A draft file that is changed or removed from outside is noticed by the next GET
// and by the status, and the pages are told.
func TestDraftChangedOnDiskIsNoticed(t *testing.T) {
	host := servedHost(t, false)
	dir := t.TempDir()
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(dir, "config.yaml")
	host.SetRunning([]byte(draftConfig))
	cookie := host.TestSessionAt(host.Addr())
	events := openStream(t, host, cookie)
	do := func(method, path, body string) string {
		req, err := http.NewRequest(method, "http://"+host.Addr()+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		data, _ := io.ReadAll(resp.Body)
		return string(data)
	}
	draftRev := func(body string) any {
		var got struct{ Draft map[string]any }
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		if got.Draft == nil {
			return nil
		}
		return got.Draft["rev"]
	}
	if body := do("POST", "/api/draft/ops", `{"rev":"`+revText(draftConfig)+`","ops":[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]}`); draftRev(body) == nil {
		t.Fatalf("ops: %s", body)
	}
	next(t, events, app.EventDraft)
	file := filepath.Join(dir, "config.draft.yaml")
	other := strings.Replace(draftConfig, "LogLevel: warn", "LogLevel: error", 1)
	if err := os.WriteFile(file, []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	// A GET reads it again.
	if got := draftRev(do("GET", "/api/config", "")); got != revText(other) {
		t.Errorf("GET /api/config says draft %v, the file is %s", got, revText(other))
	}
	if ev, _ := next(t, events, app.EventDraft); !strings.Contains(ev.data, revText(other)) {
		t.Errorf("draft event %s", ev.data)
	}
	// So does the status, with no GET.
	third := strings.Replace(draftConfig, "LogLevel: warn", "LogLevel: trace", 1) + "# a longer one\n"
	if err := os.WriteFile(file, []byte(third), 0o600); err != nil {
		t.Fatal(err)
	}
	host.Status()
	if ev, _ := next(t, events, app.EventDraft); !strings.Contains(ev.data, revText(third)) {
		t.Errorf("draft event %s", ev.data)
	}
	// A file that is removed is no draft.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if got := draftRev(do("GET", "/api/config", "")); got != nil {
		t.Errorf("draft %v after the file was removed", got)
	}
	if ev, _ := next(t, events, app.EventDraft); ev.data != `{"draft":null}` {
		t.Errorf("draft event %s", ev.data)
	}
	// One that is too large is not used, and the status says so.
	if err := os.WriteFile(file, []byte(draftConfig+"# "+strings.Repeat("x", 1<<20)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if warnings := strings.Join(host.Status().Warnings, " "); !strings.Contains(warnings, "larger than 1 MiB") {
		t.Errorf("warnings %q", warnings)
	}
}

// Draft ops, GET /api/config, DELETE /api/draft, the check, the status and a change
// of the running config, all at once: none of them waits on another for good
// (the draft routes take the draft's lock before the Host's), none answers with a
// server error, and the race detector sees nothing.
func TestDraftRoutesAtOnce(t *testing.T) {
	host := servedHost(t, false)
	dir := t.TempDir()
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(dir, "config.yaml")
	other := strings.Replace(draftConfig, "LogLevel: warn", "LogLevel: error", 1)
	if err := os.WriteFile(core.ConfigFilePath, []byte(draftConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	host.SetRunning([]byte(draftConfig))
	client := &http.Client{Timeout: 20 * time.Second}
	var sessions sync.Mutex
	session := func() *http.Cookie {
		sessions.Lock()
		defer sessions.Unlock()
		return host.TestSessionAt(host.Addr())
	}
	do := func(cookie *http.Cookie, method, path, body, ifMatch string) (int, string) {
		req, err := http.NewRequest(method, "http://"+host.Addr()+path, strings.NewReader(body))
		if err != nil {
			t.Error(err)
			return 0, ""
		}
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		if ifMatch != "" {
			req.Header.Set("If-Match", ifMatch)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return 0, ""
		}
		defer func() { _ = resp.Body.Close() }()
		data, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(data)
	}
	const rounds = 25
	var taken atomic.Int32
	var wg sync.WaitGroup
	work := func(f func(round int, cookie *http.Cookie)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cookie := session()
			for round := range rounds {
				f(round, cookie)
			}
		}()
	}
	revNow := func(cookie *http.Cookie) string {
		_, body := do(cookie, "GET", "/api/config", "", "")
		var got struct {
			Running map[string]any
			Draft   map[string]any
		}
		_ = json.Unmarshal([]byte(body), &got)
		if got.Draft != nil {
			rev, _ := got.Draft["rev"].(string)
			return rev
		}
		rev, _ := got.Running["rev"].(string)
		return rev
	}
	work(func(round int, cookie *http.Cookie) {
		level := []string{"debug", "info", "warn"}[round%3]
		code, body := do(cookie, "POST", "/api/draft/ops", `{"rev":"`+revNow(cookie)+`","ops":[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"`+level+`"}]}`, "")
		if code >= 500 {
			t.Errorf("ops: %d %s", code, body)
		}
		if code == http.StatusOK {
			taken.Add(1)
		}
	})
	work(func(_ int, cookie *http.Cookie) {
		if code, body := do(cookie, "GET", "/api/config", "", ""); code != http.StatusOK {
			t.Errorf("GET /api/config: %d %s", code, body)
		}
	})
	work(func(_ int, cookie *http.Cookie) {
		code, body := do(cookie, "DELETE", "/api/draft", "", revNow(cookie))
		if code >= 500 {
			t.Errorf("DELETE: %d %s", code, body)
		}
	})
	work(func(_ int, cookie *http.Cookie) {
		if code, body := do(cookie, "POST", "/api/draft/check", "{}", ""); code >= 500 {
			t.Errorf("check: %d %s", code, body)
		}
	})
	work(func(round int, _ *http.Cookie) {
		host.Status()
		if round%2 == 0 {
			host.SetRunning([]byte(other))
		} else {
			host.SetRunning([]byte(draftConfig))
		}
	})
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(90 * time.Second):
		t.Fatal("the routes did not finish: one waits on another")
	}
	if taken.Load() == 0 {
		t.Error("no op was ever taken, so nothing changed while the others read")
	}
}

// A session is not told where the config folder is on the machine, whatever is
// wrong with the draft; and one cause is one line.
func TestSessionIsNotToldThePathOfTheFolder(t *testing.T) {
	ops := `[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`
	// told is every answer a session gets while the draft is as set up.
	told := func(t *testing.T, d *draftEnv) string {
		var all strings.Builder
		for _, w := range []*httptest.ResponseRecorder{
			d.do("GET", "/api/config", ""),
			d.do("POST", "/api/draft/check", "{}"),
			d.opsAt(revText(draftConfig), ops),
		} {
			all.WriteString(w.Body.String() + "\n")
		}
		return all.String()
	}
	noPath := func(t *testing.T, d *draftEnv, text string) {
		t.Helper()
		lower := strings.ToLower(text)
		for _, dir := range []string{d.e.dir, filepath.ToSlash(d.e.dir), strings.ReplaceAll(d.e.dir, `\`, `\\`)} {
			if strings.Contains(lower, strings.ToLower(dir)) {
				t.Errorf("a session is told the folder %q:\n%s", dir, text)
			}
		}
	}
	t.Run("a draft that does not parse", func(t *testing.T) {
		d := newDraftEnv(t, draftConfig)
		if err := os.WriteFile(d.file(), []byte("Steps:\n  - Send: [\n    a: b\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		noPath(t, d, told(t, d))
		w := d.do("POST", "/api/draft/check", "{}")
		wantStatus(t, w, http.StatusOK)
		check := jsonBody(t, w)["check"].(map[string]any)
		lines := check["lines"].([]any)
		if len(lines) != 1 || !strings.HasPrefix(lines[0].(string), "error: config.draft.yaml is not valid YAML at line ") || !strings.HasSuffix(lines[0].(string), ".") {
			t.Errorf("lines %q", lines)
		}
	})
	t.Run("a draft that fails the check", func(t *testing.T) {
		d := newDraftEnv(t, draftConfig)
		// A reference to a file that is not there, written as a person would in the file.
		text := strings.Replace(draftConfig, "file:/run/secrets/hook", "file:not-here", 1)
		text = strings.Replace(text, "LogLevel: warn", "LogLevel: loud", 1)
		if err := os.WriteFile(d.file(), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		w := d.do("POST", "/api/draft/check", "{}")
		wantStatus(t, w, http.StatusOK)
		if jsonBody(t, w)["check"].(map[string]any)["ok"] != false {
			t.Fatalf("check %s", w.Body)
		}
		noPath(t, d, told(t, d))
	})
	t.Run("a draft file that cannot be read", func(t *testing.T) {
		d := newDraftEnv(t, draftConfig)
		if err := os.Mkdir(d.file(), 0o700); err != nil {
			t.Fatal(err)
		}
		noPath(t, d, told(t, d))
		noPath(t, d, strings.Join(d.e.host.Status().Warnings, "\n"))
	})
}

// Draft ops go by the reason the status holds: they make no probe file, however
// many there are.
func TestDraftOpsMakeNoProbeFile(t *testing.T) {
	probes := 0
	defer app.UseWriteProbe(func(string) error { probes++; return nil })()
	// The status probes again when its answer is old. Fifty ops take longer than
	// that on a busy machine, so the age is taken out of this count.
	defer app.UseProbeEvery(time.Hour)()
	d := newDraftEnv(t, draftConfig)
	for i := range 50 {
		level := []string{"debug", "info"}[i%2]
		d.ok(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"` + level + `"}]`)
	}
	if probes > 1 {
		t.Errorf("%d probes for 50 ops", probes)
	}
}

// A draft write that fails because the folder went read-only is told so, from
// the write's own error, and the held reason is looked at again.
func TestDraftWriteFailingMeansReadOnly(t *testing.T) {
	failing := false
	defer app.UseWriteProbe(func(string) error {
		if failing {
			return os.ErrPermission
		}
		return nil
	})()
	d := newDraftEnv(t, draftConfig)
	d.ok(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`)
	// The folder goes away after the last probe, so the write itself fails.
	failing = true
	if err := os.RemoveAll(d.e.dir); err != nil {
		t.Fatal(err)
	}
	w := d.opsAt(revText(draftConfig), `[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"info"}]`)
	wantStatus(t, w, http.StatusConflict)
	if body := jsonBody(t, w); body["error"] != "readonly" || !strings.Contains(w.Body.String(), "cannot be written") {
		t.Errorf("answer %s", w.Body)
	}
	if reason := d.e.host.Status().ReadOnly; reason == nil {
		t.Error("the status does not say read-only after the failed write")
	}
}

// A step added and taken out again leaves no draft: no file, and draft null.
func TestAddedStepTakenOutLeavesNoDraft(t *testing.T) {
	d := newDraftEnv(t, "ACARSProcessorSettings:\n  LogLevel: warn\n")
	if d.ok(`[{"op":"insertStep","index":0,"step":{"Send":{"Webhook":{"URL":"https://example.invalid/hook"}}}}]`) == nil || d.draftText() == "" {
		t.Fatal("the step was not added")
	}
	w := d.ops(`[{"op":"deleteStep","index":0}]`)
	wantStatus(t, w, http.StatusOK)
	if body := jsonBody(t, w); body["draft"] != nil || d.draftText() != "" {
		t.Errorf("a draft is left: %s\n%s", w.Body, d.draftText())
	}
}
