package core_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"software.sslmate.com/src/go-pkcs12"
)

const (
	tenant = "11111111-2222-3333-4444-555555555555"
	secret = "CANARY-client-secret"
)

// entra is a made-up Entra ID and managed identity endpoint. Every request for
// a token comes to it, whatever host it was for.
type entra struct {
	*testutil.FakeServer
	lock sync.Mutex
	// The host each token request was for, and its form or query.
	hosts []string
	asked []url.Values
	// Answers in place of a token.
	refuse func(w http.ResponseWriter)
	// How long a token is good for.
	life time.Duration
}

type toEntra struct{ address *url.URL }

func (r toEntra) RoundTrip(req *http.Request) (*http.Response, error) {
	sent := req.Clone(req.Context())
	sent.Header.Set("X-Asked-Host", req.URL.Host)
	sent.URL.Scheme, sent.URL.Host, sent.Host = r.address.Scheme, r.address.Host, r.address.Host
	transport := &http.Transport{DisableKeepAlives: true}
	res, err := transport.RoundTrip(sent)
	if res != nil {
		res.Request = req
	}
	return res, err
}

func newEntra(t *testing.T) *entra {
	t.Helper()
	f := &entra{FakeServer: testutil.NewFakeServer(t), life: time.Hour}
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
		host := r.Header.Get("X-Asked-Host")
		base := "https://" + host + "/" + tenant
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/openid-configuration"):
			_ = json.NewEncoder(w).Encode(map[string]string{
				"authorization_endpoint": base + "/oauth2/v2.0/authorize", "token_endpoint": base + "/oauth2/v2.0/token",
				"issuer": base + "/v2.0",
			})
		case strings.Contains(r.URL.Path, "/discovery/instance"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tenant_discovery_endpoint": base + "/v2.0/.well-known/openid-configuration",
				"metadata":                  []any{},
			})
		default:
			all := f.All()
			body, _ := url.ParseQuery(all[len(all)-1].Body)
			if r.Method == http.MethodGet {
				body = r.URL.Query()
			}
			f.lock.Lock()
			f.hosts, f.asked = append(f.hosts, host), append(f.asked, body)
			refuse := f.refuse
			f.lock.Unlock()
			if refuse != nil {
				refuse(w)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "made-up-token", "token_type": "Bearer", "expires_in": int(f.life.Seconds()),
				"expires_on": strconv.FormatInt(time.Now().Add(f.life).Unix(), 10), "resource": "https://ai.azure.com",
			})
		}
	}
	address, _ := url.Parse(f.URL)
	t.Cleanup(core.SetIdentityTransport(toEntra{address}))
	return f
}

// last is the host and values of the newest token request.
func (f *entra) last(t *testing.T) (string, url.Values) {
	t.Helper()
	f.lock.Lock()
	defer f.lock.Unlock()
	if len(f.asked) == 0 {
		t.Fatal("no token was asked for")
	}
	return f.hosts[len(f.hosts)-1], f.asked[len(f.asked)-1]
}

// azureModel tests the connection to a made-up deployment and returns the
// Authorization it was sent.
func azureModel(t *testing.T, e core.LLMEndpoint) (string, error) {
	t.Helper()
	testutil.LLMEnv(t, core.LLMSettings{})
	model := testutil.FakeModel(t, `{"ok": true}`)
	e.Provider, e.URL, e.Model = "azure", model.URL+"/openai/v1", "my-deployment"
	t.Cleanup(core.SetTokenHost(strings.TrimPrefix(model.URL, "http://")))
	if err := core.TestLLMEndpoint(context.Background(), e); err != nil {
		if len(model.All()) != 0 {
			t.Error("the model was asked without a token")
		}
		return "", err
	}
	got := model.All()[0]
	if got.Path != "/openai/v1/chat/completions" || got.Header.Get("Api-Key") != "" {
		t.Errorf("path %s, headers %v", got.Path, got.Header)
	}
	return got.Header.Get("Authorization"), nil
}

func secretEndpoint(cloud string) core.LLMEndpoint {
	return core.LLMEndpoint{
		Auth:  "azure-secret",
		Azure: core.LLMAzure{TenantID: tenant, ClientID: "made-up-app", ClientSecret: secret, Cloud: cloud},
	}
}

func TestAzureClientSecret(t *testing.T) {
	for cloud, want := range map[string]struct{ host, scope string }{
		"":             {"login.microsoftonline.com", "https://ai.azure.com/.default"},
		"usgovernment": {"login.microsoftonline.us", "https://cognitiveservices.azure.us/.default"},
		"china":        {"login.chinacloudapi.cn", "https://cognitiveservices.azure.cn/.default"},
	} {
		t.Run(cloud, func(t *testing.T) {
			f := newEntra(t)
			sent, err := azureModel(t, secretEndpoint(cloud))
			if err != nil || sent != "Bearer made-up-token" {
				t.Fatal(sent, err)
			}
			host, form := f.last(t)
			if host != want.host || !strings.Contains(form.Get("scope"), want.scope) ||
				form.Get("client_secret") != secret || form.Get("client_id") != "made-up-app" {
				t.Errorf("%s %v", host, form)
			}
		})
	}
	f := newEntra(t)
	e := secretEndpoint("")
	e.Azure.Scope = "https://cognitiveservices.azure.com/.default"
	if _, err := azureModel(t, e); err != nil {
		t.Fatal(err)
	}
	if _, form := f.last(t); !strings.Contains(form.Get("scope"), e.Azure.Scope) {
		t.Error(form)
	}
}

// One token serves the calls that follow.
func TestAzureTokenIsKept(t *testing.T) {
	f := newEntra(t)
	s := testutil.LLMEnv(t, core.LLMSettings{})
	model := testutil.FakeModel(t, testutil.Yes)
	filter := filters.LLMFilter{LLMEndpoint: secretEndpoint("")}
	filter.Provider, filter.URL, filter.Model, filter.UserPrompt = "azure", model.URL, "d", "x"
	t.Cleanup(core.SetTokenHost(strings.TrimPrefix(model.URL, "http://")))
	for i := range 3 {
		m := testutil.ReceivedMessage()
		filter.UserPrompt = "x" + strconv.Itoa(i)
		if _, _, err := filter.Filter(s, m); err != nil {
			t.Fatal(err)
		}
	}
	f.lock.Lock()
	defer f.lock.Unlock()
	if len(model.All()) != 3 || len(f.asked) != 1 {
		t.Errorf("%d calls, %d tokens", len(model.All()), len(f.asked))
	}
}

// madeUpCertificate writes a certificate and key as PEM, or as a PFX file.
func madeUpCertificate(t *testing.T, password string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "made up"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	var contents []byte
	if password != "" {
		contents, err = pkcs12.Modern.Encode(key, certificate, nil, password)
	} else {
		var pkcs8 []byte
		pkcs8, err = x509.MarshalPKCS8PrivateKey(key)
		contents = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})...)
	}
	if err != nil {
		t.Fatal(err)
	}
	return writeFile(t, string(contents))
}

func writeFile(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func certificateEndpoint(path, password string) core.LLMEndpoint {
	return core.LLMEndpoint{
		Auth:  "azure-certificate",
		Azure: core.LLMAzure{TenantID: tenant, ClientID: "made-up-app", CertificateFile: path, CertificatePassword: password},
	}
}

func TestAzureCertificate(t *testing.T) {
	for name, password := range map[string]string{"PEM": "", "PFX": "made-up-password"} {
		t.Run(name, func(t *testing.T) {
			f := newEntra(t)
			sent, err := azureModel(t, certificateEndpoint(madeUpCertificate(t, password), password))
			if err != nil || sent != "Bearer made-up-token" {
				t.Fatal(sent, err)
			}
			if _, form := f.last(t); strings.Count(form.Get("client_assertion"), ".") != 2 || form.Get("client_secret") != "" {
				t.Error(form)
			}
		})
	}
	newEntra(t)
	for name, e := range map[string]core.LLMEndpoint{
		"wrong password": certificateEndpoint(madeUpCertificate(t, "right"), "CANARY"),
		"not one":        certificateEndpoint(writeFile(t, "CANARY"), ""),
		"no key":         certificateEndpoint(writeFile(t, "-----BEGIN CANARY-----\n-----END CANARY-----\n"), ""),
		"missing":        certificateEndpoint(filepath.Join(t.TempDir(), "CANARY"), ""),
		"a folder":       certificateEndpoint(t.TempDir(), ""),
	} {
		_, err := azureModel(t, e)
		if err == nil || !strings.Contains(err.Error(), "certificate") || strings.Contains(err.Error(), "CANARY") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAzureWorkloadIdentity(t *testing.T) {
	f := newEntra(t)
	path := writeFile(t, "made.up.assertion\n")
	e := core.LLMEndpoint{Auth: "azure-workload-identity", Azure: core.LLMAzure{
		TenantID: tenant, ClientID: "made-up-app", FederatedTokenFile: path,
	}}
	sent, err := azureModel(t, e)
	if err != nil || sent != "Bearer made-up-token" {
		t.Fatal(sent, err)
	}
	if _, form := f.last(t); strings.TrimSpace(form.Get("client_assertion")) != "made.up.assertion" {
		t.Error(form)
	}
	// What AKS sets is used when the settings are unset.
	t.Setenv("AZURE_TENANT_ID", tenant)
	t.Setenv("AZURE_CLIENT_ID", "from-aks")
	t.Setenv("AZURE_FEDERATED_TOKEN_FILE", path)
	if _, err := azureModel(t, core.LLMEndpoint{Auth: "azure-workload-identity"}); err != nil {
		t.Fatal(err)
	}
	if _, form := f.last(t); form.Get("client_id") != "from-aks" {
		t.Error(form)
	}
	e.Azure.FederatedTokenFile = filepath.Join(t.TempDir(), "CANARY")
	if _, err := azureModel(t, e); err == nil || !strings.Contains(err.Error(), "FederatedTokenFile") || strings.Contains(err.Error(), "CANARY") {
		t.Error(err)
	}
}

// noPlatform clears what tells azidentity where it runs.
func noPlatform(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"IDENTITY_ENDPOINT", "IDENTITY_HEADER", "IDENTITY_SERVER_THUMBPRINT", "MSI_ENDPOINT", "MSI_SECRET", "IMDS_ENDPOINT",
		"AZURE_POD_IDENTITY_AUTHORITY_HOST", "AZURE_TENANT_ID", "AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET",
		"AZURE_FEDERATED_TOKEN_FILE", "AZURE_TOKEN_CREDENTIALS", "AZURE_AUTHORITY_HOST",
	} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

// Microsoft's library keeps the tokens of managed identities for the whole
// process, by identity. A test that wants to see the request for one uses an
// identity of its own, or, where there is none to name, a token that is so near its
// end that no later test is given it.

// IMDS, the virtual machine's own endpoint.
func TestAzureManagedIdentityIMDS(t *testing.T) {
	noPlatform(t)
	f := newEntra(t)
	f.life = time.Minute
	sent, err := azureModel(t, core.LLMEndpoint{Auth: "azure-managed-identity"})
	if err != nil || sent != "Bearer made-up-token" {
		t.Fatal(sent, err)
	}
	if host, query := f.last(t); host != "169.254.169.254" || query.Get("resource") != "https://ai.azure.com" || query.Has("client_id") {
		t.Error(host, query)
	}
}

// App Service and Container Apps give the endpoint in variables. The real
// client reaches it, with BlockPrivateAddresses on.
func TestAzureManagedIdentityAppService(t *testing.T) {
	noPlatform(t)
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "identity-token", "token_type": "Bearer", "resource": "https://ai.azure.com",
			"expires_on": strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10),
		})
	}
	t.Setenv("IDENTITY_ENDPOINT", f.URL+"/msi/token")
	t.Setenv("IDENTITY_HEADER", "made-up-header")
	// A proxy is not used for it.
	t.Setenv("HTTP_PROXY", "http://192.0.2.1:1")
	core.SetDialRules(core.ACARSProcessorSettings{BlockPrivateAddresses: true})
	t.Cleanup(func() { core.SetDialRules(core.ACARSProcessorSettings{}) })
	client, resource := "made-up-"+rand.Text(), "/subscriptions/x/"+rand.Text()
	for i, tc := range []struct{ client, resource, key, value string }{
		{client, "", "client_id", client},
		{"", resource, "mi_res_id", resource},
	} {
		e := core.LLMEndpoint{Auth: "azure-managed-identity", Azure: core.LLMAzure{
			ClientID: tc.client, ManagedIdentityResourceID: tc.resource,
		}}
		sent, err := azureModel(t, e)
		if err != nil || sent != "Bearer identity-token" {
			t.Fatal(sent, err)
		}
		all := f.All()
		if len(all) != i+1 {
			t.Fatalf("%d requests for a token, want %d", len(all), i+1)
		}
		query, _ := url.ParseQuery(all[i].Query)
		if query.Get(tc.key) != tc.value {
			t.Error(query)
		}
	}
}

func TestAzureDefaultChain(t *testing.T) {
	noPlatform(t)
	f := newEntra(t)
	t.Setenv("AZURE_TENANT_ID", tenant)
	t.Setenv("AZURE_CLIENT_ID", "from-the-environment")
	t.Setenv("AZURE_CLIENT_SECRET", secret)
	sent, err := azureModel(t, core.LLMEndpoint{Auth: "azure-default"})
	if err != nil || sent != "Bearer made-up-token" {
		t.Fatal(sent, err)
	}
	if _, form := f.last(t); form.Get("client_id") != "from-the-environment" {
		t.Error(form)
	}
}

// The error says what to do and repeats nothing of the reply.
func TestAzureTokenRefused(t *testing.T) {
	f := newEntra(t)
	f.refuse = func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"invalid_client","error_description":"AADSTS7000215: CANARY-body `+secret+`","error_codes":[7000215]}`)
	}
	_, err := azureModel(t, secretEndpoint(""))
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"unable to sign in", "401", "AADSTS7000215", "secret's value"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in %v", want, err)
		}
	}
	for _, leak := range []string{"CANARY", tenant, "made-up-app"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("%q in %v", leak, err)
		}
	}
}

func TestIdentityClientFollowsNoRedirect(t *testing.T) {
	target := testutil.NewFakeServer(t)
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}
	res, err := core.NewIdentityClient(true).Post(f.URL, "text/plain", strings.NewReader("CANARY"))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusTemporaryRedirect || len(target.All()) != 0 {
		t.Error(res.Status, len(target.All()))
	}
}

func TestAzureRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"filtered":    {400, `{"error":{"code":"content_filter","message":"CANARY"}}`, "content filter blocked"},
		"temperature": {400, `{"error":{"code":"unsupported_value","param":"temperature","message":"CANARY"}}`, "Temperature: -1"},
		"effort":      {400, `{"error":{"code":"unsupported_parameter","param":"reasoning_effort"}}`, "ReasoningEffort"},
		"other":       {400, `{"error":{"code":"unsupported_value","param":"CANARY"}}`, "reasoning model"},
		"a number":    {400, `{"error":{"code":400,"message":"CANARY"}}`, "reasoning model"},
		"not JSON":    {400, `CANARY`, "reasoning model"},
		"key":         {401, `CANARY`, "APIKey"},
		"role":        {403, `CANARY`, "Cognitive Services OpenAI User"},
		"deployment":  {404, `CANARY`, "deployment's name"},
	} {
		testutil.LLMEnv(t, core.LLMSettings{})
		server := testutil.NewFakeServer(t)
		server.Respond = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		}
		err := core.TestLLMEndpoint(context.Background(), core.LLMEndpoint{Provider: "azure", URL: server.URL, Model: "d", APIKey: "k"})
		var status *core.StatusError
		if !errors.As(err, &status) || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "CANARY") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Azure says in milliseconds how long to wait.
func TestAzureRetryAfterMilliseconds(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	server := fakeAnswers(t, http.Header{"Retry-After-Ms": {"20"}, "Retry-After": {"60"}}, http.StatusTooManyRequests)
	err := core.TestLLMEndpoint(context.Background(), core.LLMEndpoint{Provider: "azure", URL: server.URL, Model: "d", APIKey: "k"})
	if len(server.All()) != 2 {
		t.Error(len(server.All()), err)
	}
}

func TestAzureAddresses(t *testing.T) {
	const v1 = "https://r.openai.azure.com/openai/v1"
	for given, want := range map[string]string{
		"https://r.openai.azure.com":                                                   v1,
		"https://r.openai.azure.com/":                                                  v1,
		"https://r.openai.azure.com/openai":                                            v1,
		"https://r.openai.azure.com/openai/v1/":                                        v1,
		"https://r.openai.azure.com/openai/responses?api-version=x":                    v1,
		"https://r.openai.azure.com/openai/deployments/d/chat/completions?api-version": v1,
		"https://r.services.ai.azure.com/api/projects/p":                               "https://r.services.ai.azure.com/api/projects/p/openai/v1",
		"https://r.services.ai.azure.com/api/projects/p/openai/v1":                     "https://r.services.ai.azure.com/api/projects/p/openai/v1",
		"https://gateway.example/models/v1":                                            "https://gateway.example/models/v1",
	} {
		if got := (core.LLMEndpoint{Provider: "azure", URL: given}).BaseURL(); got != want {
			t.Errorf("%s: %s", given, got)
		}
	}
	for cloud, want := range map[string]string{
		"": v1, "public": v1, "usgovernment": "https://r.openai.azure.us/openai/v1", "china": "https://r.openai.azure.cn/openai/v1",
	} {
		e := core.LLMEndpoint{Provider: "azure", Model: "d", UserPrompt: "x", Azure: core.LLMAzure{ResourceName: "r", Cloud: cloud}}
		info := e.EndpointInfo("LLM")
		// Known to be elsewhere by its domain.
		if got := e.BaseURL(); got != want || len(info.Problems) != 1 || strings.Contains(strings.Join(info.Required, " "), "URL") {
			t.Errorf("%s: %s %v %v", cloud, got, info.Problems, info.Required)
		}
	}
	for _, name := range []string{"evil.example/x", "a.b", "r@host", "-r"} {
		e := core.LLMEndpoint{Provider: "azure", Model: "d", Azure: core.LLMAzure{ResourceName: name}}
		if got := e.BaseURL(); got != "" {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestAzureSettingProblems(t *testing.T) {
	app := core.LLMAzure{TenantID: tenant, ClientID: "c", ClientSecret: "CANARY"}
	local := "http://127.0.0.1:1"
	azure := "https://r.openai.azure.com"
	for name, tc := range map[string]struct {
		e    core.LLMEndpoint
		want string
	}{
		"a good one":         {core.LLMEndpoint{Provider: "azure", URL: azure, MessageTextLeavesThisMachine: true, Auth: "azure-secret", Azure: app}, ""},
		"missing":            {core.LLMEndpoint{Provider: "azure", URL: azure, MessageTextLeavesThisMachine: true, Auth: "azure-secret"}, "Azure.TenantID, Azure.ClientID, Azure.ClientSecret"},
		"no certificate":     {core.LLMEndpoint{Provider: "azure", URL: azure, MessageTextLeavesThisMachine: true, Auth: "azure-certificate", Azure: app}, "CertificateFile"},
		"not azure":          {core.LLMEndpoint{Provider: "openai", URL: azure, MessageTextLeavesThisMachine: true, Auth: "azure-default"}, "Provider: azure"},
		"settings elsewhere": {core.LLMEndpoint{URL: local, Azure: app}, "Provider: azure"},
		"a key too":          {core.LLMEndpoint{Provider: "azure", URL: local, Auth: "azure-secret", Azure: app, APIKey: "CANARY"}, "remove APIKey"},
		"no Auth":            {core.LLMEndpoint{Provider: "azure", URL: local, Azure: app}, "set Auth"},
		"two identities":     {core.LLMEndpoint{Provider: "azure", URL: local, Auth: "azure-managed-identity", Azure: core.LLMAzure{ClientID: "a", ManagedIdentityResourceID: "b"}}, "not both"},
		"in the clear":       {core.LLMEndpoint{Provider: "azure", URL: "http://r.openai.azure.com", Auth: "azure-default", MessageTextLeavesThisMachine: true}, "https://"},
		"Ollama's URL":       {core.LLMEndpoint{Provider: "azure", URL: "http://127.0.0.1:11434/v1", Auth: "azure-default"}, "sent nowhere else"},
		"another host":       {core.LLMEndpoint{Provider: "azure", URL: "https://openai.azure.com.example/v1", Auth: "azure-default", MessageTextLeavesThisMachine: true}, "sent nowhere else"},
		"two addresses":      {core.LLMEndpoint{Provider: "azure", URL: local, Azure: core.LLMAzure{ResourceName: "r"}}, "not both"},
		"a bad name":         {core.LLMEndpoint{Provider: "azure", Azure: core.LLMAzure{ResourceName: "CANARY.example"}}, "name alone"},
		"a bad cloud":        {core.LLMEndpoint{Provider: "azure", URL: local, Azure: core.LLMAzure{Cloud: "CANARY"}}, "Cloud"},
	} {
		tc.e.Model, tc.e.UserPrompt = "d", "x"
		problems := errors.Join(tc.e.EndpointInfo("LLM").Problems...)
		switch {
		case tc.want == "" && problems != nil:
			t.Errorf("%s: %v", name, problems)
		case tc.want != "" && (problems == nil || !strings.Contains(problems.Error(), tc.want) || strings.Contains(problems.Error(), "CANARY")):
			t.Errorf("%s: %v", name, problems)
		}
	}
}

// The secrets may be file:PATH, and relative paths start at the config's folder.
func TestAzureSecretsAndPaths(t *testing.T) {
	f := filters.LLMFilter{LLMEndpoint: core.LLMEndpoint{Azure: core.LLMAzure{CertificateFile: "c.pem", FederatedTokenFile: "t"}}}
	var names []string
	for _, s := range f.Secrets() {
		names = append(names, s.Name)
	}
	if got := strings.Join(names, " "); got != "URL APIKey Azure.ClientSecret Azure.CertificatePassword SignIn: ClientSecret AWS.AccessKeyID AWS.SecretAccessKey AWS.SessionToken" {
		t.Error(got)
	}
	dir := t.TempDir()
	f.ResolvePaths(dir)
	if f.Azure.CertificateFile != filepath.Join(dir, "c.pem") || f.Azure.FederatedTokenFile != filepath.Join(dir, "t") {
		t.Error(f.Azure)
	}
}

// A URL left at another service's gets no token, checked config or not.
func TestAzureTokenOnlyToAzure(t *testing.T) {
	f := newEntra(t)
	s := testutil.LLMEnv(t, core.LLMSettings{})
	model := testutil.FakeModel(t, testutil.Yes)
	filter := filters.LLMFilter{LLMEndpoint: secretEndpoint("")}
	filter.Provider, filter.URL, filter.Model, filter.UserPrompt = "azure", model.URL+"/v1", "d", "x"
	_, _, err := filter.Filter(s, testutil.ReceivedMessage())
	f.lock.Lock()
	defer f.lock.Unlock()
	if err == nil || !strings.Contains(err.Error(), "sent nowhere else") || len(model.All()) != 0 || len(f.asked) != 0 {
		t.Error(err, len(model.All()), len(f.asked))
	}
}

// Anyone who rents API Management gets a name under azure-api.net, so a token
// does not go there. It is still known to be elsewhere.
func TestAzureNoTokenToAPIManagement(t *testing.T) {
	const gateway = "https://made-up.azure-api.net/openai/v1"
	u, err := url.Parse(gateway)
	if err != nil || core.AzureTakesToken(u) {
		t.Error("a token may go to API Management", err)
	}
	e := core.LLMEndpoint{Provider: "azure", URL: gateway, Model: "d", UserPrompt: "x", Auth: "azure-default"}
	problems := errors.Join(e.EndpointInfo("LLM").Problems...)
	for _, want := range []string{"sent nowhere else", "MessageTextLeavesThisMachine"} {
		if problems == nil || !strings.Contains(problems.Error(), want) {
			t.Errorf("no %q in %v", want, problems)
		}
	}
}

// A token is asked for only for the model services.
func TestAzureScope(t *testing.T) {
	for _, scope := range []string{
		"https://ai.azure.com/.default", "https://cognitiveservices.azure.com/.default",
		"https://cognitiveservices.azure.us/.default", "https://cognitiveservices.azure.cn/.default",
	} {
		e := secretEndpoint("")
		e.Provider, e.URL, e.Model, e.UserPrompt = "azure", "https://r.openai.azure.com", "d", "x"
		e.MessageTextLeavesThisMachine, e.Azure.Scope = true, scope
		if problems := e.EndpointInfo("LLM").Problems; len(problems) != 0 {
			t.Error(scope, problems)
		}
	}
	f := newEntra(t)
	e := secretEndpoint("")
	e.Azure.Scope = "https://graph.microsoft.com/.default?CANARY"
	_, err := azureModel(t, e)
	e.Provider, e.URL, e.Model, e.UserPrompt = "azure", "https://r.openai.azure.com", "d", "x"
	problems := errors.Join(e.EndpointInfo("LLM").Problems...)
	for _, got := range []error{err, problems} {
		if got == nil || !strings.Contains(got.Error(), "Azure.Scope") || strings.Contains(got.Error(), "CANARY") {
			t.Error(got)
		}
	}
	f.lock.Lock()
	defer f.lock.Unlock()
	if len(f.asked) != 0 {
		t.Error("a token was asked for", f.asked)
	}
}

// A refused token is not given again: the next one is asked of Entra ID.
func TestAzureRefusedTokenIsReplaced(t *testing.T) {
	f := newEntra(t)
	fetch := llmauth.AzureToken(llmauth.AzureCredential{
		Method: llmauth.AzureClientSecret, TenantID: tenant, ClientID: "made-up-app", ClientSecret: secret,
		Scope: "https://ai.azure.com/.default",
	}, core.NewIdentityClient(false))
	for range 2 {
		if _, _, err := fetch(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	f.lock.Lock()
	defer f.lock.Unlock()
	if len(f.asked) != 2 {
		t.Errorf("%d token requests, want 2", len(f.asked))
	}
}

// The default chain stays with the identity it first signed in as.
func TestAzureDefaultKeepsItsIdentity(t *testing.T) {
	noPlatform(t)
	f := newEntra(t)
	t.Setenv("AZURE_TENANT_ID", tenant)
	t.Setenv("AZURE_CLIENT_ID", "first")
	t.Setenv("AZURE_CLIENT_SECRET", secret)
	fetch := llmauth.AzureToken(llmauth.AzureCredential{Method: llmauth.AzureDefault, Scope: "https://ai.azure.com/.default"},
		core.NewIdentityClient(true))
	for _, id := range []string{"first", "second"} {
		t.Setenv("AZURE_CLIENT_ID", id)
		if _, _, err := fetch(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	f.lock.Lock()
	defer f.lock.Unlock()
	for _, asked := range f.asked {
		if asked.Get("client_id") != "first" {
			t.Error("signed in as", asked.Get("client_id"))
		}
	}
}

// A variable left in the environment does not send a secret or an assertion of
// a certificate to another sign-in address.
func TestAzureAuthorityHost(t *testing.T) {
	noPlatform(t)
	t.Setenv("AZURE_AUTHORITY_HOST", "https://login.example.invalid/")
	for name, tc := range map[string]struct {
		e           core.LLMEndpoint
		environment bool
	}{
		"secret":      {secretEndpoint(""), false},
		"certificate": {certificateEndpoint(madeUpCertificate(t, ""), ""), false},
		"workload identity": {core.LLMEndpoint{Auth: "azure-workload-identity", Azure: core.LLMAzure{
			TenantID: tenant, ClientID: "made-up-app", FederatedTokenFile: writeFile(t, "made.up.assertion"),
		}}, true},
	} {
		f := newEntra(t)
		if _, err := azureModel(t, tc.e); err != nil {
			t.Fatal(name, err)
		}
		// MSAL checks an address it does not know with the public one, so
		// every request is looked at.
		var mentioned bool
		for _, r := range f.All() {
			mentioned = mentioned || strings.Contains(r.Header.Get("X-Asked-Host")+r.Query, "login.example.invalid")
		}
		if mentioned != tc.environment {
			t.Errorf("%s: heeded the variable: %v", name, mentioned)
		}
	}
}

// A path to another machine would hand it this account's Windows sign-in.
func TestLLMRefusesNetworkAndDevicePaths(t *testing.T) {
	newEntra(t)
	for _, path := range []string{
		`\\CANARY.invalid\share\file`, "//CANARY.invalid/share/file", `\\?\C:\CANARY`, `\\.\pipe\CANARY`,
		`/\CANARY.invalid\share\file`, `\??\C:\CANARY`,
	} {
		for name, e := range map[string]core.LLMEndpoint{
			"CertificateFile":    certificateEndpoint(path, ""),
			"FederatedTokenFile": {Auth: "azure-workload-identity", Azure: core.LLMAzure{TenantID: tenant, ClientID: "c", FederatedTokenFile: path}},
		} {
			_, err := azureModel(t, e)
			if err == nil || !strings.Contains(err.Error(), "network or device path") || strings.Contains(err.Error(), "CANARY") {
				t.Errorf("%s %s: %v", name, path, err)
			}
		}
		testutil.LLMEnv(t, core.LLMSettings{})
		model := testutil.FakeModel(t, `{"ok": true}`)
		err := core.TestLLMEndpoint(context.Background(), core.LLMEndpoint{URL: model.URL, Model: "d", APIKeyFile: path})
		if err == nil || !strings.Contains(err.Error(), "network or device path") || strings.Contains(err.Error(), "CANARY") {
			t.Errorf("APIKeyFile %s: %v", path, err)
		}
	}
}

// Only a sign-in that may use the platform's own endpoint dials a private
// address with BlockPrivateAddresses on.
func TestAzureDirectDialOnlyForTheIdentityEndpoint(t *testing.T) {
	noPlatform(t)
	core.SetDialRules(core.ACARSProcessorSettings{BlockPrivateAddresses: true})
	t.Cleanup(func() { core.SetDialRules(core.ACARSProcessorSettings{}) })
	server := testutil.NewFakeServer(t)
	for platform, reaches := range map[bool]bool{true: true, false: false} {
		res, err := core.NewIdentityClient(platform).Get(server.URL)
		if err == nil {
			_ = res.Body.Close()
		}
		if reaches != (err == nil) || !reaches && !errors.Is(err, core.ErrBlockedAddress) {
			t.Error(platform, err)
		}
	}
	for auth, want := range map[string]bool{
		"azure-secret": false, "azure-certificate": false, "azure-workload-identity": false,
		"azure-managed-identity": true, "azure-default": true,
	} {
		// The library keeps a token of the machine's own identity for the whole process, and
		// one that lives longer would be found by the tests after this one.
		newEntra(t).life = time.Minute
		var got []bool
		restore := core.RecordIdentityClients(func(platform bool) { got = append(got, platform) })
		// Only the client it is given is looked at.
		e := secretEndpoint("")
		e.Auth, e.Azure.CertificateFile = auth, "made-up"
		_, _ = azureModel(t, e)
		restore()
		if len(got) != 1 || got[0] != want {
			t.Error(auth, got)
		}
	}
}
