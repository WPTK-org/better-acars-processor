package app_test

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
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
	d := newDraftEnv(t, draftConfig)
	draft := d.ok(`[{"op":"set","path":["ACARSProcessorSettings","Timezone"],"value":"${BAP_TEST_ZONE}"}]`)
	check := draft["check"].(map[string]any)
	all := strings.Join(toStrings(check["lines"]), "\n")
	if strings.Contains(all, "Canary") || check["ok"] != false {
		t.Errorf("check %v", check)
	}
	if !strings.Contains(all, "${BAP_TEST_ZONE}") {
		t.Errorf("the check lines do not name the variable:\n%s", all)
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
		d := newDraftEnv(t, draftConfig)
		draft := d.ok(`[{"op":"set","path":["ACARSProcessorSettings","Timezone"],"value":"` + ref + `"}]`)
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
