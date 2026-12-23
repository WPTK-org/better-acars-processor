package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth/signin"
)

// How long a sign-in waits for the person.
const signInTimeout = 15 * time.Minute

// What OpenAI's terms ask the person to know.
const chatGPTTerms = `This lets the program use your ChatGPT plan. OpenAI offers it for programs you run yourself:
only on this installation, controlled by you alone, for your own requests. It is not for a shared
or hosted instance. To use it, the config also needs SignIn: {BackgroundUse: true}.
`

// signInConfig loads the config as far as it can be read: a sign-in is made
// before the config can pass its checks.
func signInConfig(out io.Writer) {
	if abs, err := filepath.Abs(core.ConfigFilePath); err == nil {
		core.ConfigFilePath = abs
	}
	if _, err := config.LoadConfig(); err != nil {
		_, _ = fmt.Fprintln(out, "note: the config has problems, which -check lists; signing in goes on")
	}
}

// geminiClient is the OAuth client the gemini blocks of c name.
func geminiClient(c config.Config) (id, secret string, err error) {
	for _, block := range config.LLMBlocks(c) {
		e := block.Endpoint
		if e.Provider != "gemini" || e.SignIn.ClientID == "" {
			continue
		}
		if id != "" && (id != e.SignIn.ClientID || secret != e.SignIn.ClientSecret) {
			return "", "", errors.New("the config's gemini blocks name different OAuth clients: only one can be signed in")
		}
		id, secret = e.SignIn.ClientID, e.SignIn.ClientSecret
	}
	if id == "" || secret == "" {
		return "", "", errors.New("set SignIn: {ClientID, ClientSecret} in a LLM block with Provider: gemini first (see docs/ai-signin.md)")
	}
	return id, secret, nil
}

// RunLLMSignIn signs in to provider in a browser and returns the exit code. The
// browser may be sent back to this machine, or the person pastes the
// address it was sent to into in.
func RunLLMSignIn(ctx context.Context, out io.Writer, in io.Reader, provider string) int {
	say := func(format string, args ...any) { _, _ = fmt.Fprintf(out, format+"\n", args...) }
	fail := func(err error) int {
		say("error: %v", err)
		return 1
	}
	if !slices.Contains(signin.Providers, provider) {
		say("-llm-signin takes %s", strings.Join(signin.Providers, ", "))
		return 2
	}
	signInConfig(out)
	ctx, cancel := context.WithTimeout(ctx, signInTimeout)
	defer cancel()
	request := signin.Request{Provider: provider}
	switch provider {
	case signin.ChatGPT:
		say("%s", chatGPTTerms)
	case signin.Gemini:
		var err error
		if request.ClientID, request.ClientSecret, err = geminiClient(config.Active); err != nil {
			return fail(err)
		}
	}
	listener, err := signin.Listen(ctx, provider)
	if err != nil {
		return fail(err)
	}
	defer listener.Close()
	request.RedirectURL = listener.URL
	manager := core.NewSignInManager()
	session, err := manager.Start(ctx, request)
	if err != nil {
		return fail(err)
	}
	say("Open this address in a browser and sign in:\n\n%s\n", session.URL)
	say("If the browser is on another computer, it ends on a page that does not load. Copy the whole\naddress of that page from the address bar and paste it here.")
	if session.CodeURL != "" && session.CodeURL != session.URL {
		say("Or open this one instead, which shows a code to paste here:\n\n%s\n", session.CodeURL)
	}
	callback := listener.Wait(session)
	pasted := make(chan string)
	go func() {
		lines := bufio.NewScanner(in)
		for lines.Scan() {
			if line := strings.TrimSpace(lines.Text()); line != "" {
				select {
				case pasted <- line:
				case <-ctx.Done():
					return
				}
			}
		}
		// Without an input, only the browser can answer.
	}()
	for {
		var input string
		select {
		case input = <-callback:
		case input = <-pasted:
		case <-ctx.Done():
			return fail(errors.New("no answer from the browser, so nothing was changed"))
		}
		switch err := session.Finish(ctx, input); {
		case errors.Is(err, signin.ErrInput):
			say("%v. Paste it again.", err)
			continue
		case err != nil:
			return fail(err)
		}
		break
	}
	say("Signed in. The tokens are in %s. Keep that file private.", manager.Path)
	if provider == signin.ChatGPT {
		models, err := manager.Models(ctx)
		if err != nil {
			say("The account's models could not be listed: %v", err)
			return 0
		}
		say("Models this account may use, for Model:")
		for _, model := range models {
			say("  %s  (%s)", core.CleanReply(model.Slug, 100, false), core.CleanReply(model.Name, 100, false))
		}
	}
	return 0
}

// RunLLMSignOut ends the sign-in to provider and returns the exit code.
func RunLLMSignOut(ctx context.Context, out io.Writer, provider string) int {
	if !slices.Contains(signin.Providers, provider) {
		_, _ = fmt.Fprintf(out, "-llm-signout takes %s\n", strings.Join(signin.Providers, ", "))
		return 2
	}
	signInConfig(out)
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	note, err := core.NewSignInManager().SignOut(ctx, provider)
	if err != nil {
		_, _ = fmt.Fprintln(out, "error:", err)
		return 1
	}
	_, _ = fmt.Fprintln(out, note)
	return 0
}

// RunLLMTest asks every configured model one made-up question and returns 1 if
// any does not answer as asked.
func RunLLMTest(ctx context.Context, out io.Writer) int {
	if abs, err := filepath.Abs(core.ConfigFilePath); err == nil {
		core.ConfigFilePath = abs
	}
	if _, err := config.LoadConfig(); err != nil {
		printLines(out, prefixed("error: ", strings.Split(err.Error(), "\n")))
		return config.ExitConfig
	}
	blocks := config.LLMBlocks(config.Active)
	if len(blocks) == 0 {
		_, _ = fmt.Fprintln(out, "no LLM filter or annotator is configured")
		return 0
	}
	exit := 0
	for _, block := range blocks {
		result := "ok"
		if err := core.TestLLMEndpoint(ctx, block.Endpoint); err != nil {
			result, exit = "failed: "+err.Error(), 1
		}
		_, _ = fmt.Fprintf(out, "%s (model %q): %s\n", block.Where, block.Endpoint.Model, result)
		if ctx.Err() != nil {
			return 1
		}
	}
	return exit
}

// RunLLMCommand runs -llm-signin, -llm-signout or -llm-test, whichever is set,
// and returns the exit code.
func RunLLMCommand(signInTo, signOutOf string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch {
	case signInTo != "":
		return RunLLMSignIn(ctx, os.Stdout, os.Stdin, signInTo)
	case signOutOf != "":
		return RunLLMSignOut(ctx, os.Stdout, signOutOf)
	}
	return RunLLMTest(ctx, os.Stdout)
}
