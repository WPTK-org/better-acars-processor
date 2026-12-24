package app_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// A config that holds references, a key file and a plain secret, made up.
const confirmConfig = `ACARSProcessorSettings:
  Database: {Enabled: false}
Steps:
  - Send:
      Webhook:
        URL: https://hooks.invalid/a
        Headers:
          - Name: X-One
            Value: ${HOOK_TOKEN}
          - Name: X-Two
            Value: file:token.txt
  - Send:
      Webhook:
        URL: https://hooks.invalid/b
        Headers:
          - Name: X-Lit
            Value: literal-secret
  - Filter:
      LLM: {Provider: openai, Auth: tokenfile, Model: m, UserPrompt: x, APIKeyFile: key.txt, URL: 'https://api.invalid/v1'}
  - Filter:
      Builtin: {StationID: TEST-1}
`

const (
	wrongPassword = "wrong-guess-4821"
	newRef        = "${NEWREF_9931}"
)

// withPassword posts ops against the current revision, with a password.
func (d *draftEnv) withPassword(password, ops string, opts ...reqOpt) *httptest.ResponseRecorder {
	d.t.Helper()
	body, err := json.Marshal(map[string]any{"rev": d.rev(), "ops": json.RawMessage(ops), "password": password})
	if err != nil {
		d.t.Fatal(err)
	}
	return d.do("POST", "/api/draft/ops", string(body), opts...)
}

func answerOf(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("not JSON (%d): %s", w.Code, w.Body)
	}
	return body
}

// confirmEnv is a Host over confirmConfig whose failure delay is off.
func confirmEnv(t *testing.T) *draftEnv {
	t.Helper()
	d := newDraftEnv(t, confirmConfig)
	d.e.a.SetMinFailure(0)
	return d
}

// the ops that write newRef, one of each kind that can carry a reference.
var refOps = map[string]string{
	"set":         `[{"op":"set","path":["Steps",0,"Send","Webhook","Headers",0,"Value"],"value":"` + newRef + `"}]`,
	"insertItem":  `[{"op":"insertItem","path":["Steps",0,"Send","Webhook","Headers"],"index":0,"value":{"Name":"A","Value":"` + newRef + `"}}]`,
	"insertStep":  `[{"op":"insertStep","index":4,"step":{"Send":{"Webhook":{"URL":"https://hooks.invalid/c","Headers":[{"Name":"A","Value":"` + newRef + `"}]}}}}]`,
	"setStepYAML": `[{"op":"setStepYAML","index":0,"yaml":"Send:\n  Webhook:\n    URL: https://hooks.invalid/a\n    Headers:\n      - Name: X-One\n        Value: ` + newRef + `\n"}]`,
	"comment":     `[{"op":"setStepYAML","index":3,"yaml":"# Value: ` + newRef + `\nFilter:\n  Builtin: {StationID: TEST-1}\n"}]`,
	"readsfile":   `[{"op":"set","path":["Steps",2,"Filter","LLM","APIKeyFile"],"value":"other-key.txt"}]`,
}

const referenceSentence = "This value is read from an environment variable or a file when the program runs. Enter your password to save it, or enter the value itself."

// A reference is refused as it was, with the words that ask for the password; the
// password writes it for that request; a wrong one writes nothing and says so; and
// the next request without it is refused again.
func TestDraftOpsPasswordWritesAReference(t *testing.T) {
	for name, ops := range refOps {
		t.Run(name, func(t *testing.T) {
			d := confirmEnv(t)
			want := strings.Trim(newRef, "$")
			if name == "readsfile" {
				want = "other-key.txt"
			}
			// refused: the answer is the one that asks for the password, and the
			// draft is as it was.
			refused := func(w *httptest.ResponseRecorder) {
				t.Helper()
				before := d.draftText()
				wantStatus(t, w, http.StatusUnprocessableEntity)
				body := answerOf(t, w)
				if body["error"] != "reference" || body["message"] != referenceSentence {
					t.Fatalf("answer %v", body)
				}
				if d.draftText() != before {
					t.Fatalf("the draft changed:\n%s", d.draftText())
				}
			}
			refused(d.ops(ops))
			if d.draftText() != "" {
				t.Fatalf("a draft was written:\n%s", d.draftText())
			}
			// An empty password is none.
			refused(d.withPassword("", ops))

			wrong := d.withPassword(wrongPassword, ops)
			wantStatus(t, wrong, http.StatusForbidden)
			if got := strings.TrimSpace(wrong.Body.String()); got != `{"error":"password","message":"That is not the password."}` {
				t.Errorf("a wrong password is answered %s", got)
			}
			if d.draftText() != "" {
				t.Fatalf("a draft was written for a wrong password:\n%s", d.draftText())
			}

			right := d.withPassword(goodPassword, ops)
			wantStatus(t, right, http.StatusOK)
			if got := d.draftText(); !strings.Contains(got, want) {
				t.Errorf("the draft does not hold %q:\n%s", want, got)
			}
			if right.Header().Get("Set-Cookie") != "" {
				t.Errorf("a right password made a session: %v", right.Header())
			}

			// Nothing was kept: another reference, with no password, is refused.
			other := `[{"op":"set","path":["Steps",0,"Send","Webhook","Headers",0,"Value"],"value":"${ANOTHER_ONE}"}]`
			if name == "readsfile" {
				other = `[{"op":"set","path":["Steps",2,"Filter","LLM","APIKeyFile"],"value":"third-key.txt"}]`
			}
			refused(d.ops(other))
		})
	}
}

// A reference or a key file that an object holds is asked for again when its
// destination changes, and kept when the password comes with the request. A plain
// secret is asked for with the password too.
func TestDraftOpsPasswordKeepsReferencesAcrossADestination(t *testing.T) {
	move0 := `[{"op":"set","path":["Steps",0,"Send","Webhook","URL"],"value":"https://elsewhere.invalid/"}]`
	moveLLM := `[{"op":"set","path":["Steps",2,"Filter","LLM","URL"],"value":"https://elsewhere.invalid/v1"}]`
	d := confirmEnv(t)
	for name, tc := range map[string]struct{ ops, path string }{
		"references": {move0, `["Steps",0,"Send","Webhook","Headers",0,"Value"]`},
		"key file":   {moveLLM, `["Steps",2,"Filter","LLM","APIKeyFile"]`},
	} {
		t.Run(name, func(t *testing.T) {
			w := d.ops(tc.ops)
			wantStatus(t, w, http.StatusUnprocessableEntity)
			if body := answerOf(t, w); body["error"] != "secret_needed" || !strings.Contains(w.Body.String(), strings.ReplaceAll(tc.path, " ", "")) {
				t.Fatalf("without the password: %s", w.Body)
			}
			wrong := d.withPassword(wrongPassword, tc.ops)
			wantStatus(t, wrong, http.StatusForbidden)
			if d.draftText() != "" {
				t.Fatal("a draft was written for a wrong password")
			}
			wantStatus(t, d.withPassword(goodPassword, tc.ops), http.StatusOK)
			if text := d.draftText(); !strings.Contains(text, "elsewhere.invalid") || (name == "references" && !strings.Contains(text, "${HOOK_TOKEN}")) || (name == "key file" && !strings.Contains(text, "key.txt")) {
				t.Errorf("the draft:\n%s", text)
			}
			wantStatus(t, d.do("DELETE", "/api/draft", "{}", withHeader("If-Match", `"`+revText(d.draftText())+`"`)), http.StatusNoContent)
		})
	}
	t.Run("literal secret", func(t *testing.T) {
		ops := `[{"op":"set","path":["Steps",1,"Send","Webhook","URL"],"value":"https://elsewhere.invalid/"}]`
		for _, password := range []string{"", goodPassword} {
			w := d.withPassword(password, ops)
			wantStatus(t, w, http.StatusUnprocessableEntity)
			body := answerOf(t, w)
			if body["error"] != "secret_needed" || !strings.Contains(w.Body.String(), `["Steps",1,"Send","Webhook","Headers",0,"Value"]`) {
				t.Errorf("password %q: %s", password, w.Body)
			}
			if d.draftText() != "" {
				t.Errorf("a draft was written")
			}
		}
	})
}

// The password leaves the confinement and the program's own files alone.
func TestDraftOpsPasswordDoesNotOpenThePaths(t *testing.T) {
	d := confirmEnv(t)
	for name, tc := range map[string]struct{ value, error, message string }{
		"outside": {"../elsewhere.jsonl", "outside_folder", "Steps[4].Send.JSONLines.Path must name a file inside the config folder"},
		"auth":    {"auth.json", "outside_folder", ownFileSentence},
		"config":  {"config.yaml", "outside_folder", ownFileSentence},
	} {
		t.Run(name, func(t *testing.T) {
			ops := `[{"op":"insertStep","index":4,"step":{"Send":{"JSONLines":{"Path":"` + tc.value + `"}}}}]`
			for _, password := range []string{"", goodPassword} {
				w := d.withPassword(password, ops)
				wantStatus(t, w, http.StatusUnprocessableEntity)
				body := answerOf(t, w)
				if body["error"] != tc.error || body["message"] != tc.message {
					t.Errorf("password %q: %s", password, w.Body)
				}
				if d.draftText() != "" {
					t.Errorf("a draft was written")
				}
			}
		})
	}
}

const ownFileSentence = "This is one of the program's own files. Choose another file."

// A wrong password is counted by the limiter of the login, in the same bucket, and
// the answer to a wait is the login's own.
func TestDraftOpsPasswordSharesTheLoginLimiter(t *testing.T) {
	ops := refOps["set"]
	wantWait := func(t *testing.T, w *httptest.ResponseRecorder) {
		t.Helper()
		wantStatus(t, w, http.StatusTooManyRequests)
		body := answerOf(t, w)
		wait, _ := body["retryAfter"].(float64)
		if body["error"] != "slow_down" || wait < 1 || wait > 30 || w.Header().Get("Retry-After") == "" {
			t.Errorf("the wait is %s %v", w.Body, w.Header())
		}
	}
	t.Run("here, then the login", func(t *testing.T) {
		d := confirmEnv(t)
		for range 5 {
			wantStatus(t, d.withPassword(wrongPassword, ops), http.StatusForbidden)
		}
		wantWait(t, d.withPassword(wrongPassword, ops))
		wantWait(t, d.e.login(goodPassword, from(localClient)))
		if d.draftText() != "" {
			t.Error("a draft was written")
		}
	})
	t.Run("the login, then here", func(t *testing.T) {
		d := confirmEnv(t)
		for range 5 {
			wantStatus(t, d.e.login(wrongPassword, from(localClient)), http.StatusUnauthorized)
		}
		// Even the right password waits: the tries are used up.
		wantWait(t, d.withPassword(goodPassword, ops))
		if d.draftText() != "" {
			t.Error("a draft was written")
		}
	})
	t.Run("another client has its own tries", func(t *testing.T) {
		d := confirmEnv(t)
		for range 6 {
			d.withPassword(wrongPassword, ops)
		}
		w := d.withPassword(goodPassword, ops, from("198.51.100.20:3000"))
		wantStatus(t, w, http.StatusOK)
	})
	t.Run("a right password gives its try back", func(t *testing.T) {
		d := confirmEnv(t)
		for range 4 {
			wantStatus(t, d.withPassword(wrongPassword, ops), http.StatusForbidden)
		}
		wantStatus(t, d.withPassword(goodPassword, ops), http.StatusOK)
		for range 4 {
			wantStatus(t, d.withPassword(wrongPassword, ops), http.StatusForbidden)
		}
		wantStatus(t, d.withPassword(goodPassword, ops), http.StatusOK)
	})
}

// A right password does not log anyone in, extend the session or count as a login.
func TestDraftOpsPasswordIsNotALogin(t *testing.T) {
	d := confirmEnv(t)
	other := d.e.fresh()
	w := d.withPassword(goodPassword, refOps["set"])
	wantStatus(t, w, http.StatusOK)
	if len(w.Result().Cookies()) != 0 {
		t.Errorf("cookies: %v", w.Result().Cookies())
	}
	// The other session is still the same one, and the password changes nothing of the login.
	if d.e.state(withCookie(other), from(localClient)) != app.StateIn {
		t.Error("another session ended")
	}
}

// No password, right or wrong, is in a log line, an answer, an event or a file.
func TestDraftOpsPasswordIsNeverShown(t *testing.T) {
	dir := t.TempDir()
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(core.ConfigFilePath, []byte(confirmConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	var logged lockedBuffer
	out, level := log.StandardLogger().Out, log.GetLevel()
	log.SetOutput(&logged)
	log.SetLevel(log.TraceLevel)
	t.Cleanup(func() { log.SetOutput(out); log.SetLevel(level) })

	host := app.NewHost(app.HostOptions{Listen: "127.0.0.1:0", ConfigDir: dir})
	if err := host.Serve(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Close)
	host.Auth().SetIterations(1000)
	host.Auth().SetMinFailure(0)
	cookie := host.TestSessionAt(host.Addr())
	setPassword(t, host, dir, goodPassword)
	host.SetRunning([]byte(confirmConfig))
	events := openStream(t, host, cookie)

	var answers []string
	post := func(password, ops string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "config.draft.yaml"))
		rev := revText(confirmConfig)
		if err == nil {
			rev = revText(string(data))
		}
		// Not by json.Marshal, which would refuse ops that are not JSON.
		body := fmt.Appendf(nil, `{"rev":%q,"password":%q,"ops":%s}`, rev, password, ops)
		req, _ := http.NewRequest("POST", "http://"+host.Addr()+"/api/draft/ops", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(cookie)
		resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		answers = append(answers, buf.String())
	}
	post(wrongPassword, refOps["set"])
	post(goodPassword, refOps["set"])
	post(goodPassword, refOps["insertItem"])
	post(wrongPassword, `[{"op":"set","path":["Steps",0],"value":1}]`)
	post(goodPassword, `not json`)

	seen := answers
	if ev, before := next(t, events, "draft"); ev.name == "draft" {
		seen = append(seen, ev.data)
		for _, e := range before {
			seen = append(seen, e.data)
		}
	}
	// What else the stream sent while the draft was written.
	timeout := time.After(300 * time.Millisecond)
collect:
	for {
		select {
		case e, ok := <-events:
			if !ok {
				break collect
			}
			seen = append(seen, e.data)
		case <-timeout:
			break collect
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, f := range files {
		if data, err := os.ReadFile(f); err == nil && filepath.Base(f) != "auth.json" {
			seen = append(seen, string(data))
		}
	}
	seen = append(seen, logged.String())
	all := strings.Join(seen, "\n")
	for _, password := range []string{wrongPassword, goodPassword} {
		if strings.Contains(all, password) {
			t.Errorf("%q is shown somewhere", password)
		}
	}
	if !strings.Contains(all, "draft") || !strings.Contains(strings.Join(answers, "\n"), `"error":"password"`) {
		t.Errorf("the requests did not do what the test says: %v", answers)
	}
}

// lockedBuffer is a buffer a logger and a test can both use.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// setPassword sets the password of a Host that has none, through the setup route.
func setPassword(t *testing.T, host *app.Host, dir, password string) {
	t.Helper()
	code, err := os.ReadFile(filepath.Join(dir, "setup-code.txt"))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"code": strings.TrimSpace(string(code)), "password": password})
	req, _ := http.NewRequest("POST", "http://"+host.Addr()+"/api/setup", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("setup answered %d", resp.StatusCode)
	}
}

// With no password set there is nothing to give: no session exists, so the route
// answers as it does to every request without one, and a session made by a test
// anyway meets a store that cannot say yes.
func TestDraftOpsPasswordBeforeSetup(t *testing.T) {
	e := newAuthEnv(t)
	useConfigFile(t, e, confirmConfig)
	body := `{"rev":"` + revText(confirmConfig) + `","ops":` + refOps["set"] + `,"password":"` + goodPassword + `"}`
	w := e.do("POST", "/api/draft/ops", &body, from(localClient), onHost("localhost"))
	if !loginRefusal(t, w) {
		t.Errorf("without a session: %d %s", w.Code, w.Body)
	}
	w = e.do("POST", "/api/draft/ops", &body, from(localClient), onHost("localhost"), withCookie(e.host.TestSession()))
	wantStatus(t, w, http.StatusForbidden)
	if answerOf(t, w)["error"] != "password" {
		t.Errorf("answer %s", w.Body)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "config.draft.yaml")); err == nil {
		t.Error("a draft was written")
	}
}

// A path the program writes to may not name a file that exists unless the sender
// gives the password: the answer is 422 exists, with the place and the words.
func TestDraftOpsAnExistingFileAskForThePassword(t *testing.T) {
	d := confirmEnv(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(core.ConfigFilePath), "other-file.txt"), []byte("made up"), 0o600); err != nil {
		t.Fatal(err)
	}
	ops := func(name string) string {
		return `[{"op":"insertStep","index":4,"step":{"Send":{"JSONLines":{"Path":"` + name + `"}}}}]`
	}
	w := d.withPassword("", ops("other-file.txt"))
	wantStatus(t, w, http.StatusUnprocessableEntity)
	body := answerOf(t, w)
	if body["error"] != "exists" || body["index"] != float64(0) || body["message"] != "That file exists already. Enter your password to write to it, or choose a new name." ||
		!strings.Contains(w.Body.String(), `"path":["Steps",4,"Send","JSONLines","Path"]`) {
		t.Fatalf("without the password: %s", w.Body)
	}
	if d.draftText() != "" {
		t.Fatal("a draft was written")
	}
	wantStatus(t, d.withPassword(wrongPassword, ops("other-file.txt")), http.StatusForbidden)
	wantStatus(t, d.withPassword("", ops("a-new-name.jsonl")), http.StatusOK)
	wantStatus(t, d.do("DELETE", "/api/draft", "{}", withHeader("If-Match", `"`+revText(d.draftText())+`"`)), http.StatusNoContent)
	wantStatus(t, d.withPassword(goodPassword, ops("other-file.txt")), http.StatusOK)
	if !strings.Contains(d.draftText(), "other-file.txt") {
		t.Errorf("the draft:\n%s", d.draftText())
	}
}

// A file that was written with the password stays confirmed in its draft: the next
// edit of something else needs no password, another existing file does.
func TestDraftOpsAConfirmedFileIsNotAskedAgain(t *testing.T) {
	d := confirmEnv(t)
	for _, name := range []string{"other-file.txt", "second-file.txt"} {
		if err := os.WriteFile(filepath.Join(filepath.Dir(core.ConfigFilePath), name), []byte("made up"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	insert := func(name string) string {
		return `[{"op":"insertStep","index":4,"step":{"Send":{"JSONLines":{"Path":"` + name + `"}}}}]`
	}
	wantStatus(t, d.withPassword(goodPassword, insert("other-file.txt")), http.StatusOK)
	wantStatus(t, d.ops(`[{"op":"set","path":["Steps",4,"Send","JSONLines","Delay"],"value":"5m"}]`), http.StatusOK)
	w := d.ops(`[{"op":"set","path":["Steps",4,"Send","JSONLines","Path"],"value":"second-file.txt"}]`)
	wantStatus(t, w, http.StatusUnprocessableEntity)
	if answerOf(t, w)["error"] != "exists" {
		t.Errorf("another existing file: %s", w.Body)
	}
}

// The watchlist keeps its list under a name made of its CacheFile and a mark of
// its address, so an address that makes the name of an existing file is refused
// as that file is, at the address: 422 exists, with the address as the place.
func TestDraftOpsAnAddressThatMakesAnExistingFileAsksForThePassword(t *testing.T) {
	d := confirmEnv(t)
	const address = "https://lists.example.test/made-up.csv"
	sum := sha256.Sum256([]byte(address))
	existing := "backup-" + hex.EncodeToString(sum[:4]) + ".csv"
	if err := os.WriteFile(filepath.Join(filepath.Dir(core.ConfigFilePath), existing), []byte("made up"), 0o600); err != nil {
		t.Fatal(err)
	}
	ops := `[{"op":"insertStep","index":4,"step":{"Annotate":{"Watchlist":{"CacheFile":"backup.csv"}}}},` +
		`{"op":"set","path":["Steps",4,"Annotate","Watchlist","URL"],"value":"` + address + `"}]`
	w := d.withPassword("", ops)
	wantStatus(t, w, http.StatusUnprocessableEntity)
	want := `{"error":"exists","index":1,"message":"That file exists already. Enter your password to write to it, or choose a new name.","path":["Steps",4,"Annotate","Watchlist","URL"]}`
	var got, expected map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || json.Unmarshal([]byte(want), &expected) != nil || !reflect.DeepEqual(got, expected) {
		t.Fatalf("the answer is %s, want %s", w.Body, want)
	}
	if d.draftText() != "" {
		t.Fatal("a draft was written")
	}
	wantStatus(t, d.withPassword(wrongPassword, ops), http.StatusForbidden)
	wantStatus(t, d.withPassword(goodPassword, ops), http.StatusOK)
	if _, err := os.Stat(filepath.Join(filepath.Dir(core.ConfigFilePath), existing)); err != nil {
		t.Errorf("the existing file is gone: %v", err)
	}
}

// Throwing the draft away forgets the confirmed file: the same write without the
// password is refused again.
func TestDraftOpsADiscardedDraftForgetsTheConfirmedFile(t *testing.T) {
	d := confirmEnv(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(core.ConfigFilePath), "other-file.txt"), []byte("made up"), 0o600); err != nil {
		t.Fatal(err)
	}
	ops := `[{"op":"insertStep","index":4,"step":{"Send":{"JSONLines":{"Path":"other-file.txt"}}}}]`
	wantStatus(t, d.withPassword(goodPassword, ops), http.StatusOK)
	wantStatus(t, d.do("DELETE", "/api/draft", "{}", withHeader("If-Match", `"`+revText(d.draftText())+`"`)), http.StatusNoContent)
	w := d.withPassword("", ops)
	wantStatus(t, w, http.StatusUnprocessableEntity)
	if answerOf(t, w)["error"] != "exists" {
		t.Errorf("after the draft was discarded: %s", w.Body)
	}
}
