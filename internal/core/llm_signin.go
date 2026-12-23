package core

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth/signin"
)

// Auth: signin, a sign-in made in a browser with -llm-signin. The flows and the
// token file are in internal/llmauth/signin.

// LLMSignIn is what Auth: signin needs besides the Provider.
type LLMSignIn struct {
	// gemini only: the ID of your own OAuth client of type Desktop app, from the Google Cloud console.
	ClientID string `json:",omitempty" default:""`
	// gemini only: that client's secret.
	ClientSecret string `json:",omitempty" secret:"true" default:""`
	// openai only, and needed there: you consent to the program using your ChatGPT plan by itself, in the background, as messages arrive.
	BackgroundUse bool `json:",omitempty" jsonschema:"default=false" default:"false"`
}

// SignInFile is the token file's name, in the config file's folder.
const SignInFile = "signin.json"

// SignInEndpoints are where the sign-ins go. Tests replace them.
var SignInEndpoints = signin.Public()

// geminiSignInWire speaks Gemini's native API, the only one Google documents for
// OAuth. Until a build sets it, gemini cannot be asked with a sign-in.
var geminiSignInWire wireFormat

// The one host each sign-in's key or token is sent to, over https.
var signInHosts = map[string]string{
	"openrouter": "openrouter.ai",
	"openai":     "api.openai.com",
	"gemini":     "generativelanguage.googleapis.com",
}

// signInTestHost is a mock service a test may send a made-up token to instead.
// Only tests set it.
var signInTestHost string

// boundSignIn signs only what goes to the sign-in's own service, whatever
// address the request was built from.
type boundSignIn struct {
	llmauth.Authorizer
	host string
}

func (b boundSignIn) Authorize(ctx context.Context, req *http.Request, body []byte) error {
	to := req.URL
	own := to.Scheme == "https" && to.Hostname() == b.host && (to.Port() == "" || to.Port() == "443")
	if !own && (signInTestHost == "" || to.Host != signInTestHost) {
		return errors.New("a browser sign-in is only sent to its own service: remove URL")
	}
	return b.Authorizer.Authorize(ctx, req, body)
}

func (b boundSignIn) Wait(ctx context.Context) {
	if w, ok := b.Authorizer.(llmauth.Waiter); ok {
		w.Wait(ctx)
	}
}

// waitForSignIns lets a renewal under way reach the token file before the
// program ends: the refresh token it spends works once.
func waitForSignIns(auths ...llmauth.Authorizer) {
	ctx, cancel := context.WithTimeout(context.Background(), signin.RenewalTime)
	defer cancel()
	for _, auth := range auths {
		if w, ok := auth.(llmauth.Waiter); ok {
			w.Wait(ctx)
		}
	}
}

// SignInName is the name -llm-signin takes for the Provider, empty when it has
// no sign-in.
func SignInName(provider string) string {
	switch provider {
	case "openrouter":
		return signin.OpenRouter
	case "openai":
		return signin.ChatGPT
	case "gemini":
		return signin.Gemini
	}
	return ""
}

// NewSignInManager signs in and out with the token file beside the config file.
func NewSignInManager() *signin.Manager { return signInManager(newLLMClient(true)) }

func signInManager(client *http.Client) *signin.Manager {
	return &signin.Manager{
		Path:      filepath.Join(filepath.Dir(ConfigFilePath), SignInFile),
		Write:     WriteAtomic,
		Restrict:  restrictFile,
		HTTP:      client,
		Endpoints: SignInEndpoints,
		Name:      "better-acars-processor",
	}
}

func checkSignIn(e LLMEndpoint) error {
	switch {
	case SignInName(e.Provider) == "":
		return errors.New("with Auth: signin, Provider is openrouter, openai (ChatGPT) or gemini")
	case e.URL != "":
		return errors.New("with Auth: signin, remove URL: the sign-in is only sent to the Provider's own")
	case e.APIKey != "" || e.APIKeyFile != "":
		return errors.New("with Auth: signin, remove APIKey and APIKeyFile")
	case e.Provider == "openai" && !e.SignIn.BackgroundUse:
		return errors.New("using your ChatGPT plan needs your consent to its use in the background: set SignIn: {BackgroundUse: true}")
	case e.Provider == "openai" && (e.Temperature != nil && *e.Temperature >= 0 || e.MaxOutputTokens != 0):
		return errors.New("a ChatGPT sign-in takes no Temperature or MaxOutputTokens: remove them")
	case e.Provider == "gemini" && (e.SignIn.ClientID == "" || e.SignIn.ClientSecret == ""):
		return errors.New("with Auth: signin, Provider gemini needs SignIn's ClientID and ClientSecret")
	case e.Provider == "gemini" && geminiSignInWire == nil:
		return errors.New("with Auth: signin, Provider gemini cannot be used yet: the native Gemini API is not spoken by this build")
	}
	return nil
}

func init() {
	llmAuthMethods["signin"] = llmAuthMethod{
		check: checkSignIn,
		new: func(e LLMEndpoint, client *http.Client) (llmauth.Authorizer, error) {
			name := SignInName(e.Provider)
			// Checked again: the token must not go anywhere else.
			if name == "" || e.URL != "" || e.Provider == "openai" && !e.SignIn.BackgroundUse {
				return nil, checkSignIn(e)
			}
			source := signInManager(client).Source(name, e.SignIn.ClientID, e.SignIn.ClientSecret)
			return boundSignIn{llmauth.New(llmauth.Bearer, source), signInHosts[e.Provider]}, nil
		},
	}
}

// signInWire is the API a sign-in has to use in place of the Provider's usual
// one, nil when that one does.
func signInWire(e LLMEndpoint) wireFormat {
	switch e.Provider {
	case "openai":
		return chatGPTResponses{}
	case "gemini":
		return geminiSignInWire
	}
	return nil
}
