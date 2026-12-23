package llmauth_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
)

// fakeGoogle answers as Google's token services do, and as the metadata server.
type fakeGoogle struct {
	*httptest.Server
	mu     sync.Mutex
	paths  []string
	bodies []string
	// Set to fail every request with it, and a reply that holds a secret.
	status int
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	t.Helper()
	g := &fakeGoogle{}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		g.mu.Lock()
		g.paths = append(g.paths, r.URL.Path)
		g.bodies = append(g.bodies, string(body)+" "+r.Header.Get("Authorization"))
		status := g.status
		g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Metadata-Flavor", "Google")
		switch {
		case status != 0:
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"CANARY"}`)
		case strings.HasSuffix(r.URL.Path, ":generateAccessToken"):
			_, _ = io.WriteString(w, `{"accessToken":"impersonated-token","expireTime":"2099-01-01T00:00:00Z"}`)
		case strings.HasSuffix(r.URL.Path, "/project/project-id"):
			_, _ = io.WriteString(w, "metadata-project")
		case strings.HasSuffix(r.URL.Path, "/token") && r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"access_token":"metadata-token","expires_in":3600,"token_type":"Bearer"}`)
		default:
			_, _ = io.WriteString(w, `{"access_token":"made-up-token","expires_in":3600,"token_type":"Bearer",`+
				`"issued_token_type":"urn:ietf:params:oauth:token-type:access_token"}`)
		}
	}))
	t.Cleanup(g.Close)
	trusted, iam := llmauth.GoogleEndpointTrusted, llmauth.GoogleIAMURL
	t.Cleanup(func() { llmauth.GoogleEndpointTrusted, llmauth.GoogleIAMURL = trusted, iam })
	llmauth.GoogleEndpointTrusted = func(_ string, u *url.URL) bool { return "http://"+u.Host == g.URL }
	llmauth.GoogleIAMURL = g.URL + "/v1"
	return g
}

func (g *fakeGoogle) seen() (paths, bodies string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return strings.Join(g.paths, " "), strings.Join(g.bodies, " ")
}

// noADC hides this machine's own Google credentials.
func noADC(t *testing.T, metadata string) string {
	t.Helper()
	home := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA"} {
		t.Setenv(name, home)
	}
	for _, name := range []string{"GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_QUOTA_PROJECT"} {
		t.Setenv(name, "")
	}
	// Else the library looks for the metadata server on the network.
	t.Setenv("GCE_METADATA_HOST", strings.TrimPrefix(metadata, "http://"))
	return home
}

func writeJSON(t *testing.T, path string, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func serviceAccountKey(t *testing.T, tokenURI string) map[string]any {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{
		"type": "service_account", "project_id": "key-project", "client_email": "made-up@key-project.iam.gserviceaccount.com",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), "token_uri": tokenURI,
	}
}

func userCredentials(tokenURI string) map[string]any {
	return map[string]any{
		"type": "authorized_user", "client_id": "made-up-client", "client_secret": "made-up-secret",
		"refresh_token": "made-up-refresh", "quota_project_id": "quota-project", "token_uri": tokenURI,
	}
}

func googleHeader(t *testing.T, cfg llmauth.GoogleConfig) (string, error) {
	t.Helper()
	if cfg.Scopes == nil {
		cfg.Scopes = []string{llmauth.GoogleCloudScope}
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	header, err := authorize(t, llmauth.New(llmauth.Bearer, llmauth.Google(cfg, client)))
	return header.Get("Authorization"), err
}

func TestGoogleCredentialKinds(t *testing.T) {
	g := newFakeGoogle(t)
	dir := noADC(t, g.URL)
	subject := filepath.Join(dir, "subject")
	if err := os.WriteFile(subject, []byte("made-up-subject"), 0o600); err != nil {
		t.Fatal(err)
	}
	external := map[string]any{
		"type": "external_account", "audience": "//iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/p/providers/q",
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt", "token_url": g.URL + "/sts",
		"credential_source": map[string]any{"file": subject},
	}
	federated := map[string]any{}
	for k, v := range external {
		federated[k] = v
	}
	federated["service_account_impersonation_url"] = g.URL + "/v1/projects/-/serviceAccounts/x@y.iam.gserviceaccount.com:generateAccessToken"

	for name, tc := range map[string]struct {
		credentials any
		want, asked string
	}{
		"service account":  {serviceAccountKey(t, g.URL+"/sa"), "made-up-token", "jwt-bearer"},
		"authorized user":  {userCredentials(g.URL + "/user"), "made-up-token", "made-up-refresh"},
		"federation":       {external, "made-up-token", "made-up-subject"},
		"federation as SA": {federated, "impersonated-token", "made-up-subject"},
		"gcloud impersonation": {map[string]any{
			"type":                              "impersonated_service_account",
			"service_account_impersonation_url": g.URL + "/v1/projects/-/serviceAccounts/x@y.iam.gserviceaccount.com:generateAccessToken",
			"source_credentials":                userCredentials(g.URL + "/user"),
		}, "impersonated-token", "made-up-refresh"},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeJSON(t, filepath.Join(t.TempDir(), "credentials.json"), tc.credentials)
			got, err := googleHeader(t, llmauth.GoogleConfig{CredentialsFile: path})
			if err != nil || got != "Bearer "+tc.want {
				t.Fatalf("%q, %v", got, err)
			}
			if _, bodies := g.seen(); !strings.Contains(bodies, tc.asked) {
				t.Errorf("sent %s", bodies)
			}
		})
	}
}

func TestGoogleServiceAccountAsksForTheScopes(t *testing.T) {
	g := newFakeGoogle(t)
	noADC(t, g.URL)
	path := writeJSON(t, filepath.Join(t.TempDir(), "key.json"), serviceAccountKey(t, g.URL+"/sa"))
	if _, err := googleHeader(t, llmauth.GoogleConfig{CredentialsFile: path, Scopes: []string{"scope-one", "scope-two"}}); err != nil {
		t.Fatal(err)
	}
	_, bodies := g.seen()
	form, err := url.ParseQuery(strings.TrimSpace(bodies))
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(form.Get("assertion"), ".")
	if len(parts) != 3 {
		t.Fatalf("assertion %q", form.Get("assertion"))
	}
	claims, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !strings.Contains(string(claims), `"scope":"scope-one scope-two"`) {
		t.Errorf("%s, %v", claims, err)
	}
}

func TestGoogleImpersonate(t *testing.T) {
	g := newFakeGoogle(t)
	noADC(t, g.URL)
	path := writeJSON(t, filepath.Join(t.TempDir(), "user.json"), userCredentials(g.URL+"/user"))
	cfg := llmauth.GoogleConfig{CredentialsFile: path, Impersonate: "sa@p.iam.gserviceaccount.com"}
	got, err := googleHeader(t, cfg)
	paths, bodies := g.seen()
	if err != nil || got != "Bearer impersonated-token" || !strings.Contains(paths, "serviceAccounts/sa@p.iam.gserviceaccount.com:generateAccessToken") ||
		!strings.Contains(bodies, "Bearer made-up-token") {
		t.Fatalf("%q, %v, %s", got, err, paths)
	}
	// Refused at the impersonation itself.
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "CANARY")
	}))
	t.Cleanup(iam.Close)
	llmauth.GoogleIAMURL = iam.URL
	// The sign-in's token goes to no other address than a trusted one.
	_, err = googleHeader(t, cfg)
	if err == nil || !strings.Contains(err.Error(), "not a Google address") {
		t.Error(err)
	}
	llmauth.GoogleEndpointTrusted = func(string, *url.URL) bool { return true }
	_, err = googleHeader(t, cfg)
	if err == nil || !strings.Contains(err.Error(), "roles/iam.serviceAccountTokenCreator") || strings.Contains(err.Error(), "CANARY") {
		t.Error(err)
	}
}

// Application default credentials: the environment's file, gcloud's, then the
// metadata server.
func TestGoogleDefaultCredentials(t *testing.T) {
	g := newFakeGoogle(t)
	home := noADC(t, g.URL)
	got, err := googleHeader(t, llmauth.GoogleConfig{})
	if err != nil || got != "Bearer metadata-token" {
		t.Fatalf("metadata: %q, %v", got, err)
	}
	if project := llmauth.GoogleMetadataProject(t.Context(), ""); project != "metadata-project" {
		t.Errorf("metadata project %q", project)
	}

	gcloud := filepath.Join(home, ".config")
	if runtime.GOOS == "windows" {
		gcloud = home
	}
	writeJSON(t, filepath.Join(gcloud, "gcloud", "application_default_credentials.json"), userCredentials(g.URL+"/gcloud"))
	if _, err := googleHeader(t, llmauth.GoogleConfig{}); err != nil {
		t.Fatal(err)
	}
	if project, quota := llmauth.GoogleProjects(""); project != "" || quota != "quota-project" {
		t.Errorf("projects %q %q", project, quota)
	}

	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", writeJSON(t, filepath.Join(home, "env.json"), serviceAccountKey(t, g.URL+"/env")))
	if _, err := googleHeader(t, llmauth.GoogleConfig{}); err != nil {
		t.Fatal(err)
	}
	if project, _ := llmauth.GoogleProjects(""); project != "key-project" {
		t.Errorf("project %q", project)
	}
	if paths, _ := g.seen(); !strings.Contains(paths, "/gcloud") || !strings.HasSuffix(paths, "/env") {
		t.Errorf("asked %s", paths)
	}
}

func TestGoogleRefusedCredentials(t *testing.T) {
	g := newFakeGoogle(t)
	noADC(t, g.URL)
	external := func(change map[string]any) map[string]any {
		c := map[string]any{
			"type": "external_account", "audience": "a", "subject_token_type": "t", "token_url": g.URL,
			"credential_source": map[string]any{"file": "CANARY"},
		}
		for k, v := range change {
			c[k] = v
		}
		return c
	}
	const elsewhere = "https://CANARY.example/token"
	source := func(name, value string) map[string]any {
		return map[string]any{"credential_source": map[string]any{name: value}}
	}
	large := filepath.Join(t.TempDir(), "large")
	if err := os.WriteFile(large, make([]byte, 65<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		credentials any
		want        string
	}{
		"executable":    {external(map[string]any{"credential_source": map[string]any{"executable": map[string]any{"command": "CANARY"}}}), "runs a program"},
		"certificate":   {external(map[string]any{"credential_source": map[string]any{"certificate": map[string]any{}}}), "certificate"},
		"aws elsewhere": {external(map[string]any{"credential_source": map[string]any{"environment_id": "aws1", "url": elsewhere}}), "AWS"},
		"token_url":     {external(map[string]any{"token_url": elsewhere}), "token_url"},
		"impersonation": {external(map[string]any{"service_account_impersonation_url": elsewhere}), "service_account_impersonation_url"},
		"token info":    {external(map[string]any{"token_info_url": elsewhere}), "token_info_url"},
		"token_uri":     {serviceAccountKey(t, elsewhere), "token_uri"},
		"universe":      {external(map[string]any{"universe_domain": "CANARY.example"}), "universe_domain"},
		"inner source":  {map[string]any{"type": "impersonated_service_account", "source_credentials": userCredentials(elsewhere)}, "token_uri"},
		"oauth client":  {map[string]any{"installed": map[string]any{"client_id": "CANARY"}}, "supported type"},
		"gdch":          {map[string]any{"type": "gdch_service_account"}, "supported type"},
		"not JSON":      {"CANARY", "JSON"},
		// The check read the last of two, the library merges them.
		"source twice": {raw(`{"type":"impersonated_service_account","source_credentials":` +
			marshal(t, userCredentials(elsewhere)) + `,"source_credentials":{"type":"authorized_user"}}`), "more than once"},
		// The check saw no source, the library kept the program to run.
		"source null": {raw(`{"type":"external_account","audience":"a","subject_token_type":"t",` +
			`"credential_source":{"executable":{"command":"CANARY"}},"credential_source":null}`), "more than once"},
		"other case":        {raw(`{"type":"authorized_user","token_uri":"` + elsewhere + `","Token_URI":""}`), "more than once"},
		"long s":            {raw(`{"type":"authorized_user","scope":1,"\u017fcope":2}`), "more than once"},
		"no source":         {raw(`{"type":"external_account","audience":"a","subject_token_type":"t"}`), "credential_source"},
		"empty source":      {external(map[string]any{"credential_source": map[string]any{}}), "credential_source"},
		"other environment": {external(map[string]any{"credential_source": map[string]any{"environment_id": "CANARY", "file": "x"}}), "AWS"},
		"aws verification": {external(map[string]any{"credential_source": map[string]any{
			"environment_id": "aws1", "regional_cred_verification_url": elsewhere,
		}}), "AWS"},
		"url over http":  {external(source("url", "http://CANARY.example/token")), "credential_source.url"},
		"url on the LAN": {external(source("url", "http://192.168.1.2/CANARY")), "credential_source.url"},
		"url link-local": {external(source("url", "http://169.254.169.254/CANARY")), "credential_source.url"},
		"url mapped":     {external(source("url", "https://[::ffff:169.254.169.254]/CANARY")), "credential_source.url"},
		"share":          {external(source("file", `\\canary.invalid\CANARY`)), "network share"},
		"device":         {external(source("file", `//./pipe/CANARY`)), "network share"},
		"subject folder": {external(source("file", t.TempDir())), "regular file"},
		"subject large":  {external(source("file", large)), "regular file"},
		"subject absent": {external(source("file", filepath.Join(t.TempDir(), "CANARY"))), "subject token file"},
	} {
		path := writeJSON(t, filepath.Join(t.TempDir(), "credentials.json"), tc.credentials)
		_, err := googleHeader(t, llmauth.GoogleConfig{CredentialsFile: path})
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "CANARY") || strings.Contains(err.Error(), path) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, bodies := g.seen(); bodies != "" {
		t.Errorf("a refused file was used: %s", bodies)
	}
	_, err := googleHeader(t, llmauth.GoogleConfig{CredentialsFile: filepath.Join(t.TempDir(), "CANARY")})
	if err == nil || strings.Contains(err.Error(), "CANARY") {
		t.Errorf("missing: %v", err)
	}
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

func marshal(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The addresses a credentials file may get its subject token from.
func TestGoogleSubjectTokenAddresses(t *testing.T) {
	noADC(t, "http://127.0.0.1:1")
	for name, source := range map[string]map[string]any{
		"https":       {"url": "https://idp.example.com/token"},
		"this host":   {"url": "http://localhost:8080/token"},
		"loopback":    {"url": "http://[::1]:8080/token"},
		"Azure":       {"url": "http://169.254.169.254/metadata/identity/oauth2/token?api-version=2018-02-01&resource=x"},
		"AWS default": {"environment_id": "aws1", "regional_cred_verification_url": "https://sts.{region}.amazonaws.com?Action=GetCallerIdentity&Version=2011-06-15"},
		"AWS region":  {"environment_id": "aws1", "regional_cred_verification_url": "https://sts.cn-north-1.amazonaws.com.cn?Action=GetCallerIdentity&Version=2011-06-15"},
		"AWS global":  {"environment_id": "aws1", "regional_cred_verification_url": "https://sts.amazonaws.com?Action=GetCallerIdentity&Version=2011-06-15"},
	} {
		path := writeJSON(t, filepath.Join(t.TempDir(), "credentials.json"), map[string]any{
			"type": "external_account", "quota_project_id": "accepted", "credential_source": source,
		})
		if _, quota := llmauth.GoogleProjects(path); quota != "accepted" {
			t.Errorf("%s: refused", name)
		}
	}
}

// The library repeats reply bodies in its errors.
func TestGoogleTokenErrorsRepeatNothing(t *testing.T) {
	g := newFakeGoogle(t)
	dir := noADC(t, g.URL)
	subject := filepath.Join(dir, "subject")
	if err := os.WriteFile(subject, []byte("made-up-subject"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, status := range []int{400, 401, 403, 500} {
		g.status = status
		for name, credentials := range map[string]any{
			"service account": serviceAccountKey(t, g.URL),
			"user":            userCredentials(g.URL),
			"federation": map[string]any{
				"type": "external_account", "audience": "a", "subject_token_type": "t", "token_url": g.URL,
				"credential_source": map[string]any{"file": subject},
			},
		} {
			path := writeJSON(t, filepath.Join(t.TempDir(), "credentials.json"), credentials)
			_, err := googleHeader(t, llmauth.GoogleConfig{CredentialsFile: path})
			if err == nil {
				t.Fatalf("%s %d: no error", name, status)
			}
			for _, secret := range []string{"CANARY", "made-up", "PRIVATE"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("%s %d: %v", name, status, err)
				}
			}
		}
	}
}

// Without the test's replacement only Google's own token services are sent to,
// each field to its own path.
func TestGoogleTrustedEndpoints(t *testing.T) {
	const account = "/v1/projects/-/serviceAccounts/a-b@p.iam.gserviceaccount.com:generateAccessToken"
	for _, tc := range []struct {
		field, address string
		want           bool
	}{
		{"token_uri", "https://oauth2.googleapis.com/token", true},
		{"token_uri", "https://oauth2.googleapis.com:443/token", true},
		{"token_uri", "https://accounts.google.com/o/oauth2/token", true},
		{"token_uri", "https://www.googleapis.com/oauth2/v3/token", true},
		{"token_uri", "https://www.googleapis.com/oauth2/v4/token", true},
		{"token_url", "https://sts.googleapis.com/v1/token", true},
		{"token_url", "https://sts.googleapis.com/v1/oauthtoken", true},
		{"token_url", "https://sts.us-east1.rep.googleapis.com/v1/token", true},
		{"token_info_url", "https://sts.googleapis.com/v1/introspect", true},
		{"revoke_url", "https://sts.googleapis.com/v1/revoke", true},
		{"service_account_impersonation_url", "https://iamcredentials.googleapis.com" + account, true},
		{"token_uri", "https://www.googleapis.com/upload/storage/v1/b/theirs/o?uploadType=media&name=x", false},
		{"token_uri", "https://www.googleapis.com/upload/storage/v1/b/theirs/o", false},
		{"token_uri", "https://oauth2.googleapis.com/token?x=1", false},
		{"token_uri", "https://oauth2.googleapis.com/token?", false},
		{"token_uri", "https://oauth2.googleapis.com/token#x", false},
		{"token_uri", "https://oauth2.googleapis.com/%74oken", false},
		{"token_uri", "http://oauth2.googleapis.com/token", false},
		{"token_uri", "https://user@oauth2.googleapis.com/token", false},
		{"token_uri", "https://oauth2.googleapis.com:8443/token", false},
		{"token_uri", "https://sts.googleapis.com/v1/token", false},
		{"token_url", "https://storage.googleapis.com/bucket", false},
		{"token_url", "https://sts.googleapis.com.example.com/v1/token", false},
		{"token_url", "https://sts.example.rep.googleapis.com.evil.test/v1/token", false},
		{"token_url", "http://127.0.0.1/v1/token", false},
		{"service_account_impersonation_url", "https://iamcredentials.googleapis.com/v1/x", false},
		{"service_account_impersonation_url", "https://iamcredentials.googleapis.com" + account + "/../x", false},
		{"other", "https://oauth2.googleapis.com/token", false},
	} {
		u, err := url.Parse(tc.address)
		if err != nil {
			t.Fatal(err)
		}
		if got := llmauth.GoogleEndpointTrusted(tc.field, u); got != tc.want {
			t.Errorf("%s %s: %v", tc.field, tc.address, got)
		}
	}
}

// Credentials are not read from a network share or a device.
func TestGoogleCredentialsFileOnAShare(t *testing.T) {
	noADC(t, "http://127.0.0.1:1")
	for _, path := range []string{`\\canary.invalid\share\key.json`, "//canary.invalid/share/key.json", `\\.\pipe\CANARY`, `\??\C:\CANARY`} {
		_, err := googleHeader(t, llmauth.GoogleConfig{CredentialsFile: path})
		if err == nil || !strings.Contains(err.Error(), "network share") || strings.Contains(err.Error(), "canary") {
			t.Errorf("%s: %v", path, err)
		}
	}
}
