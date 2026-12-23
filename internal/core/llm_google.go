package core

// Google Cloud: Vertex AI and the Gemini API. The native Gemini wire format is
// in llm_gemini.go, the credentials in llmauth.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
)

// LLMGoogle is what Vertex AI and the Gemini API need besides a model.
type LLMGoogle struct {
	// The Google Cloud project's ID. Unset means GOOGLE_CLOUD_PROJECT, else the one the credentials name, else the one of the Google Cloud machine this runs on. With gemini it is the project the use is counted against.
	Project string `json:",omitempty" default:""`
	// Where Vertex AI runs the model: global, us, eu or a region such as us-central1. Unset means global.
	Location string `json:",omitempty" jsonschema:"example=global,example=us-central1" default:""`
	// A service account key, gcloud credentials or workload identity federation file, used with Auth: adc. Unset means application default credentials: GOOGLE_APPLICATION_CREDENTIALS, then gcloud's file, then the Google Cloud machine's service account. A relative path starts at the config file's folder. A network share or device path is refused.
	CredentialsFile string `json:",omitempty" default:"" path:"true"`
	// Email address of a service account to act as, which the credentials must be allowed to.
	ImpersonateServiceAccount string `json:",omitempty" default:""`
}

const (
	googleDocs = "see docs/ai-google.md"
	// The Gemini API's own scope, beside the Cloud one.
	geminiScope = "https://www.googleapis.com/auth/generative-language.retriever"
)

var (
	googleProject  = regexp.MustCompile(`^([a-z0-9.-]+:)?[a-z0-9][a-z0-9-]*$`)
	googleLocation = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	serviceAccount = regexp.MustCompile(`^[a-z0-9._-]+@[a-z0-9.-]+\.gserviceaccount\.com$`)
	geminiVersion  = regexp.MustCompile(`^gemini-(\d+)(?:\.(\d+))?(?:-|$)`)
)

// Stands for the project of the credentials or the machine while a config is
// checked: the check opens no credentials file and asks nobody.
const unreadProject = "project-of-the-credentials"

// vertexProject is the project in the address. It is read from the credentials
// or asked of the metadata server only for a request, when send is set.
func vertexProject(e LLMEndpoint, send bool) string {
	project := cmp.Or(e.Google.Project, os.Getenv("GOOGLE_CLOUD_PROJECT"))
	if project == "" {
		if !send {
			return unreadProject
		}
		fromFile, quota := llmauth.GoogleProjects(e.Google.CredentialsFile)
		project = cmp.Or(fromFile, quota)
		if project == "" {
			project = llmauth.GoogleMetadataProject(context.Background(), e.Google.CredentialsFile)
		}
	}
	// Anything else could change where the request goes.
	if !googleProject.MatchString(project) {
		return ""
	}
	return project
}

// vertexURL is the base of Vertex AI's OpenAI-compatible API.
func vertexURL(e LLMEndpoint, send bool) string {
	location := e.Google.Location
	if !googleLocation.MatchString(location) {
		location = "global"
	}
	host := location + "-aiplatform.googleapis.com"
	switch location {
	case "global":
		host = "aiplatform.googleapis.com"
	case "us", "eu":
		host = "aiplatform." + location + ".rep.googleapis.com"
	}
	return "https://" + host + "/v1/projects/" + url.PathEscape(vertexProject(e, send)) +
		"/locations/" + location + "/endpoints/openapi"
}

// checkGoogle reports Google settings that cannot be right, without repeating
// them.
func checkGoogle(e LLMEndpoint) error {
	g := e.Google
	switch {
	// Its address is for chat completions, and Claude on Vertex AI is not supported.
	case e.Provider == "vertex" && e.API == "messages" && e.URL == "":
		return errors.New("the address built for Vertex AI speaks chat completions: remove API")
	case g.Project != "" && !googleProject.MatchString(g.Project):
		return errors.New("Google.Project is not a project ID")
	case g.Location != "" && !googleLocation.MatchString(g.Location):
		return errors.New("Google.Location is not global, us, eu or a region such as us-central1")
	case g.ImpersonateServiceAccount != "" && !serviceAccount.MatchString(g.ImpersonateServiceAccount):
		return errors.New("Google.ImpersonateServiceAccount is not a service account's email address")
	case llmauth.NetworkOrDevicePath(g.CredentialsFile):
		return errors.New("Google.CredentialsFile is on a network share or device path: use a local file")
	}
	return nil
}

func checkADC(e LLMEndpoint) error {
	switch {
	case e.Provider != "vertex" && e.Provider != "gemini":
		return errors.New("only Provider vertex or gemini takes Auth: adc")
	case e.APIKey != "" || e.APIKeyFile != "":
		return errors.New("with Auth: adc, set no APIKey or APIKeyFile")
	}
	return nil
}

// googleAuth signs with a Google access token.
type googleAuth struct {
	token llmauth.Authorizer
	e     LLMEndpoint
}

func adcAuth(e LLMEndpoint, client *http.Client) (llmauth.Authorizer, error) {
	if err := checkADC(e); err != nil {
		return nil, err
	}
	cfg := llmauth.GoogleConfig{
		CredentialsFile: e.Google.CredentialsFile,
		Impersonate:     e.Google.ImpersonateServiceAccount,
		Scopes:          []string{llmauth.GoogleCloudScope},
	}
	if e.Provider == "gemini" {
		cfg.Scopes = append(cfg.Scopes, geminiScope)
	}
	return googleAuth{llmauth.New(llmauth.Bearer, llmauth.Google(cfg, client)), e}, nil
}

// googleAddress tells whether a Google access token may be sent to u: to Google,
// or to this machine. Such a token opens far more than one model.
func googleAddress(u *url.URL) bool {
	host := strings.ToLower(u.Hostname())
	if ip, err := netip.ParseAddr(host); host == "localhost" || err == nil && ip.IsLoopback() {
		return true
	}
	return u.Scheme == "https" && strings.HasSuffix(host, ".googleapis.com")
}

func (a googleAuth) Authorize(ctx context.Context, req *http.Request, body []byte) error {
	if !googleAddress(req.URL) {
		return errors.New("a Google access token is only sent to an https://...googleapis.com address or to this machine: remove URL, or use another Auth")
	}
	if strings.Contains(req.URL.Path, "/projects//") {
		return errors.New("no Google Cloud project: set Google.Project")
	}
	if err := a.token.Authorize(ctx, req, body); err != nil {
		return err
	}
	// The project the use is counted against, which the credentials of a person
	// need.
	quota := os.Getenv("GOOGLE_CLOUD_QUOTA_PROJECT")
	if a.e.Provider == "gemini" {
		quota = cmp.Or(a.e.Google.Project, quota, os.Getenv("GOOGLE_CLOUD_PROJECT"))
	}
	if quota == "" {
		_, quota = llmauth.GoogleProjects(a.e.Google.CredentialsFile)
	}
	if quota != "" {
		req.Header.Set("X-Goog-User-Project", quota)
	}
	return nil
}

func (a googleAuth) Invalidate(sent http.Header) { a.token.Invalidate(sent) }

// gemini is what a Gemini model takes, by its name.
type gemini struct {
	// 0.0 for a name with no version, such as gemini-flash-latest.
	major, minor int
	name         string
}

func geminiModel(model string) (gemini, bool) {
	name := model[strings.LastIndex(model, "/")+1:]
	if !strings.HasPrefix(name, "gemini-") {
		return gemini{}, false
	}
	g := gemini{name: name}
	if version := geminiVersion.FindStringSubmatch(name); version != nil {
		g.major, _ = strconv.Atoi(version[1])
		g.minor, _ = strconv.Atoi(version[2])
	}
	return g, true
}

// takesTemperature is false from 3.6 on, which ignores it and may come to
// refuse it, and for a name that does not say its version.
func (g gemini) takesTemperature() bool {
	return g.major > 0 && (g.major < 3 || g.major == 3 && g.minor < 6)
}

// Models with the thinking level minimal, the nearest to none after 2.5.
var geminiMinimal = []string{"gemini-3-flash", "gemini-3.1-flash-lite", "gemini-3.5-flash", "gemini-3.6-flash"}

// effort is the reasoning_effort to send for the setting, "" for none. Only 2.5
// models other than Pro can stop thinking: for the rest unset and none mean the
// least the model has.
func (g gemini) effort(setting string) string {
	switch {
	case setting == "omit":
		return ""
	case setting != "" && setting != "none":
		return setting
	case g.major == 2 && g.minor == 5:
		if strings.Contains(g.name, "-pro") {
			return "low"
		}
		return "none"
	case g.major >= 3:
		for _, prefix := range geminiMinimal {
			if strings.HasPrefix(g.name, prefix) {
				return "minimal"
			}
		}
		return "low"
	}
	return ""
}

// geminiAdjust fits a chat completion to a Gemini model.
func geminiAdjust(q LLMRequest, body map[string]any) error {
	g, ok := geminiModel(q.Endpoint.Model)
	if !ok {
		return nil
	}
	delete(body, "reasoning_effort")
	if effort := g.effort(q.Endpoint.ReasoningEffort); effort != "" {
		body["reasoning_effort"] = effort
	}
	if !g.takesTemperature() {
		delete(body, "temperature")
	}
	return nil
}

// vertexAdjust names the model as Vertex AI does, publisher/model.
func vertexAdjust(q LLMRequest, body map[string]any) error {
	model := q.Endpoint.Model
	switch {
	case strings.HasPrefix(model, "claude-"), strings.HasPrefix(model, "anthropic/"):
		return errors.New("not supported yet: Claude models on Vertex AI (use Provider: anthropic)")
	case strings.HasPrefix(model, "gemini-"):
		body["model"] = "google/" + model
	}
	if _, ok := geminiModel(model); ok {
		return geminiAdjust(q, body)
	}
	// Other publishers' models may refuse reasoning_effort none.
	if q.Endpoint.ReasoningEffort == "" && strings.Contains(model, "/") {
		delete(body, "reasoning_effort")
	}
	return nil
}

// googleRetryDelay reads how long a Google API asks to wait from the body of a
// 429, which may be an error or a list of one.
func googleRetryDelay(raw []byte) time.Duration {
	type reply struct {
		Error struct {
			Details []struct {
				Type  string `json:"@type"`
				Delay string `json:"retryDelay"`
			} `json:"details"`
		} `json:"error"`
	}
	var replies []reply
	if json.Unmarshal(raw, &replies) != nil {
		var one reply
		if json.Unmarshal(raw, &one) != nil {
			return 0
		}
		replies = []reply{one}
	}
	for _, r := range replies {
		for _, d := range r.Error.Details {
			if !strings.HasSuffix(d.Type, "google.rpc.RetryInfo") {
				continue
			}
			if delay, err := time.ParseDuration(d.Delay); err == nil && delay > 0 {
				return min(delay, 24*time.Hour)
			}
		}
	}
	return 0
}

var vertexHints = map[int]string{
	http.StatusBadRequest: "check the Model's name (publisher/model), ReasoningEffort and Temperature",
	http.StatusForbidden: "grant the identity roles/aiplatform.user (Vertex AI User) on the project and enable aiplatform.googleapis.com; " +
		"with your own gcloud login the quota project also needs roles/serviceusage.serviceUsageConsumer; " + googleDocs,
	http.StatusNotFound: "check Google.Project, Google.Location and Model: not every model is in every location",
}

var geminiHints = map[int]string{
	http.StatusForbidden: "check the key; with Auth: adc or signin, grant the identity roles/serviceusage.serviceUsageConsumer on the project " +
		"and enable generativelanguage.googleapis.com; " + googleDocs,
}
