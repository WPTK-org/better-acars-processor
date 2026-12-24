package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
)

// What Azure OpenAI and Microsoft Foundry need of their own.

// LLMAzure is what Provider azure takes besides the usual settings.
type LLMAzure struct {
	// The resource's name, in place of URL: the address is made from it and Cloud.
	ResourceName string `json:",omitempty" jsonschema:"example=my-resource" default:"" sendsto:"true"`
	// Directory (tenant) ID, for Auth azure-secret, azure-certificate and azure-workload-identity.
	TenantID string `json:",omitempty" default:""`
	// Application (client) ID. With azure-managed-identity, that of a user-assigned identity; unset there means the system-assigned one.
	ClientID string `json:",omitempty" default:""`
	// The application's secret value, for Auth azure-secret.
	ClientSecret string `json:",omitempty" default:"" secret:"true"`
	// A PEM file with the certificate and its unencrypted key, or a PFX file, for Auth azure-certificate. A relative path starts at the config file's folder.
	CertificateFile string `json:",omitempty" default:"" path:"true"`
	// Password of a PFX CertificateFile.
	CertificatePassword string `json:",omitempty" default:"" secret:"true"`
	// Resource ID of a user-assigned identity, in place of ClientID, for azure-managed-identity.
	ManagedIdentityResourceID string `json:",omitempty" default:""`
	// The token file of azure-workload-identity. Unset means AZURE_FEDERATED_TOKEN_FILE, which AKS sets. A relative path starts at the config file's folder.
	FederatedTokenFile string `json:",omitempty" default:"" path:"true"`
	// What the token is for: https://ai.azure.com/.default or https://cognitiveservices.azure.com/.default (or its .us or .cn form). Unset means the first, or the Cognitive Services scope of a government or China Cloud.
	Scope string `json:",omitempty" jsonschema:"example=https://cognitiveservices.azure.com/.default" default:""`
	// Which Azure the resource and the sign-in are in. Unset means public, except that azure-workload-identity and azure-default sign in where AZURE_AUTHORITY_HOST says, if it is set.
	Cloud string `json:",omitempty" jsonschema:"enum=,enum=public,enum=usgovernment,enum=china" default:"" sendsto:"true"`
}

// azureClouds is what differs between the Azures.
var azureClouds = map[string]struct{ domain, scope string }{
	"":             {".openai.azure.com", "https://ai.azure.com/.default"},
	"public":       {".openai.azure.com", "https://ai.azure.com/.default"},
	"usgovernment": {".openai.azure.us", "https://cognitiveservices.azure.us/.default"},
	"china":        {".openai.azure.cn", "https://cognitiveservices.azure.cn/.default"},
}

// The Auth names of the Entra ID sign-ins.
var azureAuths = map[string]string{
	"azure-secret":            llmauth.AzureClientSecret,
	"azure-certificate":       llmauth.AzureClientCertificate,
	"azure-managed-identity":  llmauth.AzureManagedIdentity,
	"azure-workload-identity": llmauth.AzureWorkloadIdentity,
	"azure-default":           llmauth.AzureDefault,
}

func init() {
	for name, method := range azureAuths {
		llmAuthMethods[name] = llmAuthMethod{
			check: func(e LLMEndpoint) error { return checkAzureAuth(name, e) },
			new: func(e LLMEndpoint, _ *http.Client) (llmauth.Authorizer, error) {
				a := e.Azure
				token := llmauth.AzureToken(llmauth.AzureCredential{
					Method: method, TenantID: a.TenantID, ClientID: a.ClientID, ResourceID: a.ManagedIdentityResourceID,
					ClientSecret: a.ClientSecret, CertificateFile: a.CertificateFile, CertificatePassword: a.CertificatePassword,
					FederatedTokenFile: a.FederatedTokenFile, Cloud: a.Cloud,
					Scope: cmp.Or(a.Scope, azureClouds[a.Cloud].scope),
				}, newIdentityClient(method == llmauth.AzureManagedIdentity || method == llmauth.AzureDefault))
				return azureOnly{llmauth.New(llmauth.Bearer, llmauth.NewCached(token))}, nil
			},
		}
	}
}

func checkAzureAuth(auth string, e LLMEndpoint) error {
	a := e.Azure
	var missing []string
	need := func(name, value string) {
		if value == "" {
			missing = append(missing, name)
		}
	}
	switch azureAuths[auth] {
	case llmauth.AzureClientSecret:
		need("Azure.TenantID", a.TenantID)
		need("Azure.ClientID", a.ClientID)
		need("Azure.ClientSecret", a.ClientSecret)
	case llmauth.AzureClientCertificate:
		need("Azure.TenantID", a.TenantID)
		need("Azure.ClientID", a.ClientID)
		need("Azure.CertificateFile", a.CertificateFile)
	case llmauth.AzureManagedIdentity:
		if a.ClientID != "" && a.ManagedIdentityResourceID != "" {
			return errors.New("set Azure.ClientID or Azure.ManagedIdentityResourceID, not both")
		}
	}
	u, err := url.Parse(e.baseURL())
	switch {
	case e.Provider != "azure":
		return fmt.Errorf("with Auth: %s, set Provider: azure", auth)
	case e.APIKey != "" || e.APIKeyFile != "":
		return fmt.Errorf("with Auth: %s, remove APIKey and APIKeyFile", auth)
	case len(missing) > 0:
		return fmt.Errorf("with Auth: %s, set %s", auth, strings.Join(missing, ", "))
	// A file: URL is read before it is used, and checked again then.
	case err == nil && u.Host != "" && !azureTakesToken(u):
		return fmt.Errorf("with Auth: %s, %w", auth, errNotAzure)
	}
	return checkAzureScope(a.Scope)
}

// checkAzureScope keeps a token to the model services.
func checkAzureScope(scope string) error {
	switch scope {
	case "", "https://ai.azure.com/.default", "https://cognitiveservices.azure.com/.default",
		"https://cognitiveservices.azure.us/.default", "https://cognitiveservices.azure.cn/.default":
		return nil
	}
	return errors.New("Azure.Scope is unset, https://ai.azure.com/.default, or " +
		"https://cognitiveservices.azure.com/.default or its .us or .cn form")
}

var errNotAzure = errors.New("the address must be https:// on a domain of Azure's, such as openai.azure.com: " +
	"an Entra ID token is sent nowhere else. A gateway, API Management's included, takes APIKey")

// azureTakesToken is whether an Entra ID token may be sent to u. It stands for
// an identity that may reach more than this model, so a URL left at another
// service's must not get it. Tests replace it.
var azureTakesToken = func(u *url.URL) bool {
	return u.Scheme == "https" && isAzureHost(strings.ToLower(strings.TrimSuffix(u.Hostname(), ".")))
}

// azureOnly signs only what goes to Azure.
type azureOnly struct{ llmauth.Authorizer }

func (a azureOnly) Authorize(ctx context.Context, req *http.Request, body []byte) error {
	if !azureTakesToken(req.URL) {
		return errNotAzure
	}
	return a.Authorizer.Authorize(ctx, req, body)
}

// azureProblems are the settings that no sign-in's own check covers.
func (e LLMEndpoint) azureProblems() (problems []error) {
	a := e.Azure
	if a == (LLMAzure{}) {
		return nil
	}
	if e.Provider != "azure" {
		return []error{errors.New("the Azure settings need Provider: azure")}
	}
	if a.ResourceName != "" {
		if e.URL != "" {
			problems = append(problems, errors.New("set URL or Azure.ResourceName, not both"))
		}
		if !azureResourceName.MatchString(a.ResourceName) {
			problems = append(problems, errors.New("Azure.ResourceName is the resource's name alone, of letters, digits and hyphens"))
		}
	}
	if _, ok := azureClouds[a.Cloud]; !ok {
		problems = append(problems, errors.New("Azure.Cloud is not one of china, public, usgovernment"))
	}
	if e.cloudClaude() && (a.Cloud == "usgovernment" || a.Cloud == "china") && a.ResourceName != "" {
		problems = append(problems, errors.New("only the public Azure cloud is documented to serve Claude models: "+
			"set URL in place of Azure.ResourceName if your cloud serves them"))
	}
	entra := a.TenantID != "" || a.ClientID != "" || a.ClientSecret != "" || a.CertificateFile != "" ||
		a.ManagedIdentityResourceID != "" || a.FederatedTokenFile != ""
	if _, ok := azureAuths[e.Auth]; !ok && entra {
		problems = append(problems, fmt.Errorf("sign-in settings of Azure are set: set Auth to one of %s", namesOf(azureAuths)))
	}
	return problems
}

var (
	azureResourceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,62}$`)
	azureProjectPath  = regexp.MustCompile(`^/api/projects/[^/]+(/openai)?$`)
)

// azureBaseURL is the v1 API's address, from what the portal shows: the
// resource's or project's endpoint, the whole base, or a deployment's target
// URI. Another path, such as a gateway's, is kept.
func azureBaseURL(e LLMEndpoint) string {
	if e.URL == "" {
		cloud, ok := azureClouds[e.Azure.Cloud]
		if !ok || !azureResourceName.MatchString(e.Azure.ResourceName) {
			return ""
		}
		if e.cloudClaude() {
			// Microsoft documents it in the public cloud alone.
			if e.Azure.Cloud != "" && e.Azure.Cloud != "public" {
				return ""
			}
			return "https://" + e.Azure.ResourceName + ".services.ai.azure.com/anthropic/v1"
		}
		return "https://" + e.Azure.ResourceName + cloud.domain + "/openai/v1"
	}
	u, err := url.Parse(e.URL)
	if err != nil || u.Host == "" {
		return e.URL
	}
	path := strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/chat/completions")
	switch {
	case e.cloudClaude():
		path = azureClaudePath(path)
	case path == "" || path == "/openai" || path == "/openai/responses" || strings.HasPrefix(path, "/openai/deployments/"):
		path = "/openai/v1"
	case azureProjectPath.MatchString(path):
		path = strings.TrimSuffix(path, "/openai") + "/openai/v1"
	}
	// Neither API takes an api-version.
	u.Path, u.RawPath, u.RawQuery, u.Fragment = path, "", "", ""
	return u.String()
}

func (a *LLMAzure) resolvePaths(dir string) {
	for _, path := range []*string{&a.CertificateFile, &a.FederatedTokenFile} {
		if *path != "" && !filepath.IsAbs(*path) {
			*path = filepath.Join(dir, *path)
		}
	}
}

// Secrets are the settings that may be file:PATH and are never logged.
func (e *LLMEndpoint) Secrets() []SecretSetting {
	return append([]SecretSetting{
		{Name: "URL", Value: &e.URL}, {Name: "APIKey", Value: &e.APIKey},
		{Name: "Azure.ClientSecret", Value: &e.Azure.ClientSecret},
		{Name: "Azure.CertificatePassword", Value: &e.Azure.CertificatePassword},
		{Name: "SignIn: ClientSecret", Value: &e.SignIn.ClientSecret},
	}, e.AWS.Secrets()...)
}

var azureHints = map[int]string{
	http.StatusBadRequest: reasoningHint,
	http.StatusUnauthorized: "the service does not accept the key or token: check APIKey, or the identity's tenant and " +
		"Azure.Scope; the resource may have key access switched off",
	http.StatusForbidden: "give the identity the role Cognitive Services OpenAI User on an Azure OpenAI resource, or " +
		"Foundry User (once Azure AI User) on a Foundry one, and wait some minutes; or the resource's network rules refuse this machine",
	http.StatusNotFound:        "Model is the deployment's name, and URL ends in /openai/v1",
	http.StatusTooManyRequests: "the deployment's requests or tokens per minute are used up",
}

var errPromptFiltered = fmt.Errorf("the service's content filter blocked the message: %w", errRefused)

// azureFailure reads why a request was refused, and repeats none of it.
func azureFailure(status int, body []byte) error {
	var reply struct {
		Error struct {
			Code  any    `json:"code"`
			Param string `json:"param"`
		} `json:"error"`
	}
	if status != http.StatusBadRequest || json.Unmarshal(body, &reply) != nil {
		return nil
	}
	switch reply.Error.Code {
	case "content_filter":
		return errPromptFiltered
	case "unsupported_parameter", "unsupported_value":
		// The words are ours: the reply's are only looked up.
		advice := map[string]string{
			"temperature":      "the model takes no such temperature: set Temperature: -1",
			"reasoning_effort": "the model takes no such reasoning_effort: set ReasoningEffort to low, or to omit",
			"response_format":  "the model takes no structured replies: deploy one that does",
		}
		if words := advice[reply.Error.Param]; words != "" {
			return errors.New(words)
		}
	}
	return nil
}

// isLocalHost is localhost, or an address of this machine or a private network,
// written as one.
func isLocalHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && localAddress(ip)
}

// newIdentityClient makes the client that asks for Entra ID tokens. It never
// carries message text, so MessageTextLeavesThisMachine does not bear on it.
// It dials as other outside calls do, except with platform, for a sign-in that
// may use a managed identity: the platform gives that endpoint as a link-local,
// loopback or private address, which is then reached directly, through no
// proxy, whatever BlockPrivateAddresses says. Tests replace it.
var newIdentityClient = func(platform bool) *http.Client {
	dialer := net.Dialer{Timeout: DialTimeout}
	guarded := guardedDial(dialer)
	transport := &http.Transport{
		Proxy:       http.ProxyFromEnvironment,
		DialContext: guarded,
		// A request that is given up does not end the handshake.
		TLSHandshakeTimeout: DialTimeout,
		// A token is asked for about once an hour.
		DisableKeepAlives: true,
	}
	if platform {
		direct := dialer
		direct.Control = func(_, resolved string, _ syscall.RawConn) error {
			to, err := netip.ParseAddrPort(resolved)
			if err != nil || !localAddress(to.Addr()) {
				return ErrBlockedAddress
			}
			return nil
		}
		transport.Proxy = func(req *http.Request) (*url.URL, error) {
			if isLocalHost(req.URL.Hostname()) {
				return nil, nil
			}
			return http.ProxyFromEnvironment(req)
		}
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			if host, _, err := net.SplitHostPort(address); err == nil && isLocalHost(host) {
				return direct.DialContext(ctx, network, address)
			}
			return guarded(ctx, network, address)
		}
	}
	// A redirect is never followed: it would move the credential elsewhere.
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Domains of Azure's model services, which Microsoft alone runs: a token may go
// to these.
var azureDomains = []string{
	".openai.azure.com", ".services.ai.azure.com", ".cognitiveservices.azure.com", ".inference.ai.azure.com",
	".models.ai.azure.com", ".openai.azure.us", ".cognitiveservices.azure.us", ".openai.azure.cn",
	".cognitiveservices.azure.cn",
}

// API Management's domain, where any Azure customer can register a name.
const azureGatewayDomain = ".azure-api.net"

func isAzureHost(host string) bool {
	return slices.ContainsFunc(azureDomains, func(d string) bool { return strings.HasSuffix(host, d) })
}
