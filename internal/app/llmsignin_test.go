package app_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// The command line from a pasted code to a tested config, with made-up services.
func TestLLMCommands(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	keys := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"key":"made-up-key"}`))
	}))
	t.Cleanup(keys.Close)
	endpoints := core.SignInEndpoints
	core.SignInEndpoints.OpenRouterKeys = keys.URL
	path := core.ConfigFilePath
	t.Cleanup(func() { core.SignInEndpoints, core.ConfigFilePath = endpoints, path })
	dir := t.TempDir()
	core.ConfigFilePath = filepath.Join(dir, "config.yaml")
	ctx := context.Background()

	var out strings.Builder
	if exit := app.RunLLMSignIn(ctx, &out, strings.NewReader("junk\nmade-up-code\n"), "openrouter"); exit != 0 {
		t.Fatalf("%d: %s", exit, &out)
	}
	if s := out.String(); !strings.Contains(s, "https://openrouter.ai/auth?") || !strings.Contains(s, "Paste it again") || strings.Contains(s, "made-up-key") {
		t.Errorf("%s", s)
	}
	if _, err := os.Stat(filepath.Join(dir, core.SignInFile)); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	config := "Steps:\n  - Filter:\n      LLM:\n        URL: " + testutil.FakeModel(t, `{"ok": true}`).URL +
		"\n        Model: made-up\n        UserPrompt: made-up\n" +
		"    Annotate:\n      LLM:\n        URL: " + testutil.FakeModel(t, `no`).URL + "\n        Model: other\n        UserPrompt: made-up\n"
	if err := os.WriteFile(core.ConfigFilePath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if exit := app.RunLLMTest(ctx, &out); exit != 1 || !strings.Contains(out.String(), `step 1 Filter.LLM (model "made-up"): ok`) ||
		!strings.Contains(out.String(), `step 1 Annotate.LLM (model "other"): failed`) {
		t.Errorf("%d: %s", exit, &out)
	}

	out.Reset()
	if exit := app.RunLLMSignOut(ctx, &out, "openrouter"); exit != 0 || !strings.Contains(out.String(), "deleted here") {
		t.Errorf("%d: %s", exit, &out)
	}
	for _, name := range []string{"", "other"} {
		if app.RunLLMSignIn(ctx, io.Discard, strings.NewReader(""), name) != 2 || app.RunLLMSignOut(ctx, io.Discard, name) != 2 {
			t.Errorf("%q was taken", name)
		}
	}
}
