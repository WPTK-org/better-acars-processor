package signin_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth/signin"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// failing is a Write that fails for the calls from number first to number last,
// counted from 1.
func failing(first, last int) func(string, []byte) error {
	calls := 0
	return func(path string, data []byte) error {
		calls++
		if calls >= first && calls <= last {
			return errors.New("in use")
		}
		return core.WriteAtomic(path, data)
	}
}

func signedInFile(t *testing.T, f *fake) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "signin.json")
	signInChatGPT(t, f, f.manager(path))
	return path
}

// A virus scanner holds the file for a moment just after the token is renewed.
func TestRotatedTokenIsSavedAgain(t *testing.T) {
	f := newFake(t)
	path := signedInFile(t, f)
	m := f.manager(path)
	// The first write is the check before renewing.
	m.Write = failing(2, 3)
	if token, err := m.Source(signin.ChatGPT, "", "").Token(t.Context()); token != "access-1" || err != nil {
		t.Fatalf("%q %v", token, err)
	}
	if !strings.Contains(stored(t, path), "refresh-1") {
		t.Error("the renewed token is not in the file")
	}
}

func TestRotatedTokenIsKeptInMemory(t *testing.T) {
	f := newFake(t)
	path := signedInFile(t, f)
	m := f.manager(path)
	m.Write = failing(2, 1<<30)
	source := m.Source(signin.ChatGPT, "", "")
	if token, err := source.Token(t.Context()); token != "access-1" || err != nil {
		t.Fatalf("%q %v", token, err)
	}
	// Another source of this program, as after the config is applied again, with
	// the file still not writable.
	if token, err := m.Source(signin.ChatGPT, "", "").Token(t.Context()); token != "access-1" || err != nil {
		t.Errorf("%q %v", token, err)
	}
	// The file can be written again: the next renewal spends the newest token.
	m = f.manager(path)
	source = m.Source(signin.ChatGPT, "", "")
	if token, err := source.Token(t.Context()); token != "access-1" || err != nil {
		t.Errorf("%q %v", token, err)
	}
	source.Invalidate("access-1")
	if token, err := source.Token(t.Context()); token != "access-2" || err != nil {
		t.Errorf("%q %v", token, err)
	}
	if sent := f.sent("/token"); len(sent) != 3 || sent[2].Get("refresh_token") != "refresh-1" {
		t.Errorf("refreshes: %v", sent)
	}
}

// A token kept only in memory is lost with the program, so it is written as soon
// as the folder allows: when next asked for, and when the program stops.
func TestUnsavedTokenIsWrittenLater(t *testing.T) {
	for name, later := range map[string]func(*testing.T, llmauth.TokenSource){
		"asked for": func(t *testing.T, source llmauth.TokenSource) {
			if token, err := source.Token(t.Context()); token != "access-1" || err != nil {
				t.Errorf("%q %v", token, err)
			}
		},
		"stopping": func(t *testing.T, source llmauth.TokenSource) {
			source.(llmauth.Waiter).Wait(t.Context())
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			path := signedInFile(t, f)
			m := f.manager(path)
			var warnings []string
			m.Warn = func(s string) { warnings = append(warnings, s) }
			// Negative: no wait, however coarse the clock.
			m.ResaveEvery, m.SaveRetry = -1, time.Millisecond
			writable, writes := false, 0
			m.Write = func(path string, data []byte) error {
				writes++
				// The first is the check before renewing.
				if writes > 1 && !writable {
					return &fs.PathError{Op: "open", Path: path, Err: fs.ErrPermission}
				}
				return core.WriteAtomic(path, data)
			}
			source := m.Source(signin.ChatGPT, "", "")
			for range 3 {
				if token, err := source.Token(t.Context()); token != "access-1" || err != nil {
					t.Fatalf("%q %v", token, err)
				}
			}
			if len(warnings) != 1 || strings.Contains(warnings[0], "access-1") || strings.Contains(warnings[0], "refresh-") ||
				strings.Contains(warnings[0], path) {
				t.Fatalf("%q", warnings)
			}
			writable = true
			later(t, source)
			if !strings.Contains(stored(t, path), "refresh-1") {
				t.Error("the renewed token is not in the file")
			}
			before := writes
			later(t, source)
			if writes != before {
				t.Error("written again with nothing to write")
			}
		})
	}
}

func TestSignOutStopsARunningProgram(t *testing.T) {
	f := newFake(t)
	path := signedInFile(t, f)
	source := f.manager(path).Source(signin.ChatGPT, "", "")
	if token, err := source.Token(t.Context()); token != "access-1" || err != nil {
		t.Fatalf("%q %v", token, err)
	}
	// Another program signs out.
	if _, err := f.manager(path).SignOut(t.Context(), signin.ChatGPT); err != nil {
		t.Fatal(err)
	}
	if token, err := source.Token(t.Context()); token != "" || err == nil || !strings.Contains(err.Error(), "-llm-signin chatgpt") {
		t.Errorf("after signing out: %q %v", token, err)
	}
	// And signs in again, to what counts at once.
	signInChatGPT(t, f, f.manager(path))
	if token, err := source.Token(t.Context()); token != "access-2" || err != nil {
		t.Errorf("after signing in again: %q %v", token, err)
	}
}

func TestReducedScopeIsNotUsed(t *testing.T) {
	f := newFake(t)
	path := signedInFile(t, f)
	f.refreshScope = "openid offline_access"
	source := f.manager(path).Source(signin.ChatGPT, "", "")
	for range 2 {
		if token, err := source.Token(t.Context()); token != "" || err == nil {
			t.Errorf("%q %v", token, err)
		}
	}
	// After a restart too.
	restarted := f.manager(path).Source(signin.ChatGPT, "", "")
	for range 2 {
		if token, err := restarted.Token(t.Context()); token != "" || err == nil || !strings.Contains(err.Error(), "no longer granted") {
			t.Errorf("%q %v", token, err)
		}
	}
	if f.refreshes != 1 {
		t.Errorf("%d refreshes", f.refreshes)
	}
}

// A stop waits for a renewal whose caller has given up.
func TestWaitForARenewal(t *testing.T) {
	testutil.Bubble(t, waitForARenewal)
}

func waitForARenewal(t *testing.T) {
	f := newBubbleFake(t)
	path := signedInFile(t, f)
	arrived, release := make(chan struct{}), make(chan struct{})
	f.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(arrived)
		<-release
		f.serve(w, r)
	})
	source := f.manager(path).Source(signin.ChatGPT, "", "")
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-arrived; cancel() }()
	if _, err := source.Token(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	waiter, ok := source.(llmauth.Waiter)
	if !ok {
		t.Fatal("the source cannot be waited for")
	}
	done := make(chan struct{})
	go func() { waiter.Wait(context.Background()); close(done) }()
	synctest.Wait()
	select {
	case <-done:
		t.Error("did not wait")
	default:
	}
	close(release)
	<-done
	if !strings.Contains(stored(t, path), "refresh-1") {
		t.Error("the renewed token is not in the file")
	}
}

func TestStartChecksTheFileCanBeWritten(t *testing.T) {
	f := newFake(t)
	for _, r := range []signin.Request{
		{Provider: signin.OpenRouter},
		{Provider: signin.ChatGPT, RedirectURL: redirect},
		{Provider: signin.Gemini, RedirectURL: redirect, ClientID: "made-up-client", ClientSecret: "made-up-secret"},
	} {
		path := filepath.Join(t.TempDir(), "signin.json")
		// Kept from before, so chatgpt has nothing new to write.
		if err := os.WriteFile(path, []byte(`{"host_id":"urn:uuid:made-up"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		m := f.manager(path)
		m.Write = failing(1, 1<<30)
		if _, err := m.Start(t.Context(), r); err == nil || !strings.Contains(err.Error(), "cannot write") {
			t.Errorf("%s: %v", r.Provider, err)
		}
	}
}

func TestFailedFinishRevokes(t *testing.T) {
	gemini := signin.Request{Provider: signin.Gemini, RedirectURL: redirect, ClientID: "made-up-client", ClientSecret: "made-up-secret"}
	chatGPT := signin.Request{Provider: signin.ChatGPT, RedirectURL: redirect}
	all := "https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/generative-language.retriever"
	for name, tc := range map[string]struct {
		request signin.Request
		scope   string
		// The writes fail once the sign-in has started.
		unwritable bool
		refuse     bool
		revoked    int
		says       string
	}{
		"chatgpt without the plan":    {request: chatGPT, scope: "openid", revoked: 1, says: "revoked"},
		"chatgpt not saved":           {request: chatGPT, scope: planScope, unwritable: true, revoked: 1, says: "revoked"},
		"chatgpt revocation refused":  {request: chatGPT, scope: "openid", refuse: true, revoked: 1, says: "ChatGPT's settings"},
		"gemini without a permission": {request: gemini, scope: "openid", says: "myaccount.google.com/connections"},
		"gemini not saved":            {request: gemini, scope: all, unwritable: true, says: "myaccount.google.com/connections"},
		"openrouter not saved":        {request: signin.Request{Provider: signin.OpenRouter}, unwritable: true, says: "openrouter.ai/settings/keys"},
	} {
		f := newFake(t)
		f.scope = tc.scope
		if tc.refuse {
			f.revokeStatus = http.StatusBadRequest
		}
		m := f.manager(filepath.Join(t.TempDir(), "signin.json"))
		s, q := f.start(t, m, tc.request)
		if tc.unwritable {
			m.Write = failing(1, 1<<30)
		}
		input := callback(q, "&client_id=oaiapp_made-up")
		if tc.request.Provider == signin.OpenRouter {
			input = "made-up-code"
		}
		err := s.Finish(t.Context(), input)
		if err == nil || !strings.Contains(err.Error(), tc.says) || len(f.sent("/revoke")) != tc.revoked {
			t.Errorf("%s: %d revocations, %v", name, len(f.sent("/revoke")), err)
		}
		if tc.revoked == 1 && len(f.sent("/revoke")) == 1 && f.sent("/revoke")[0].Get("token") != "refresh-0" {
			t.Errorf("%s: revoked %v", name, f.sent("/revoke")[0])
		}
	}
}

// Google's revocation ends every token of the project, the kept one too.
func TestFailedFinishSparesAKeptGeminiSignIn(t *testing.T) {
	f := newFake(t)
	f.scope = "https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/generative-language.retriever"
	m := f.manager(filepath.Join(t.TempDir(), "signin.json"))
	r := signin.Request{Provider: signin.Gemini, RedirectURL: redirect, ClientID: "made-up-client", ClientSecret: "made-up-secret"}
	s, q := f.start(t, m, r)
	if err := s.Finish(t.Context(), callback(q, "")); err != nil {
		t.Fatal(err)
	}
	f.scope = "openid"
	s, q = f.start(t, m, r)
	err := s.Finish(t.Context(), callback(q, ""))
	if err == nil || !strings.Contains(err.Error(), "myaccount.google.com/connections") || len(f.sent("/revoke")) != 0 {
		t.Errorf("%d revocations, %v", len(f.sent("/revoke")), err)
	}
}

func TestTokenFileOthersCanRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no permission bits")
	}
	f := newFake(t)
	path := signedInFile(t, f)
	if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // what is tested
		t.Fatal(err)
	}
	if _, err := f.manager(path).Source(signin.Gemini, "a", "b").Token(t.Context()); err == nil || !strings.Contains(err.Error(), "-llm-signin") {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", info.Mode(), err)
	}
}

func TestLinkedFilesAreRefused(t *testing.T) {
	f := newFake(t)
	other := signedInFile(t, f)
	for _, name := range []string{"signin.json", "signin.json.lock"} {
		if name == "signin.json.lock" && runtime.GOOS == "windows" {
			continue
		}
		dir := t.TempDir()
		if err := os.Symlink(other, filepath.Join(dir, name)); err != nil {
			t.Skip("cannot make a link:", err)
		}
		source := f.manager(filepath.Join(dir, "signin.json")).Source(signin.ChatGPT, "", "")
		if token, err := source.Token(t.Context()); token != "" || err == nil || strings.Contains(err.Error(), "-llm-signin") {
			t.Errorf("%s: %q %v", name, token, err)
		}
	}
}

func TestLockFileIsRestricted(t *testing.T) {
	f := newFake(t)
	path := filepath.Join(t.TempDir(), "signin.json")
	m := f.manager(path)
	var restricted []string
	m.Restrict = func(p string) error { restricted = append(restricted, p); return nil }
	f.start(t, m, signin.Request{Provider: signin.OpenRouter})
	if !slices.Contains(restricted, path+".lock") {
		t.Errorf("%q", restricted)
	}
}

func TestSignInFilesAreIgnored(t *testing.T) {
	for file, prefix := range map[string]string{".gitignore": "", ".dockerignore": "**/"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", file))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Fields(string(raw))
		for _, pattern := range []string{"signin.json*", ".*.tmp", "auth.json"} {
			if !slices.Contains(lines, prefix+pattern) {
				t.Errorf("%s lacks %s", file, prefix+pattern)
			}
		}
	}
}
