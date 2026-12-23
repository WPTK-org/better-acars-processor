package llmauth

// Google Cloud access tokens: from a credentials file, gcloud's application
// default credentials or the metadata server of a Google Cloud machine.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"time"

	"cloud.google.com/go/compute/metadata"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// GoogleCloudScope is what Vertex AI takes.
const GoogleCloudScope = "https://www.googleapis.com/auth/cloud-platform"

const (
	// Larger than any credentials file there is.
	maxCredentialsFile = 256 << 10
	// Asked of an impersonated service account.
	impersonatedLifetime = "3600s"
)

var (
	// GoogleIAMURL is where a service account is impersonated. Tests replace it.
	GoogleIAMURL = "https://iamcredentials.googleapis.com/v1"
	// GoogleEndpointTrusted tells whether a credentials file may send its
	// secrets to u. Tests replace it.
	GoogleEndpointTrusted = googleEndpoint
)

var googleHosts = regexp.MustCompile(`^((oauth2|sts|iamcredentials)(\.[a-z0-9-]+\.rep)?\.googleapis\.com|accounts\.google\.com|www\.googleapis\.com)$`)

func googleEndpoint(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && (u.Port() == "" || u.Port() == "443") && googleHosts.MatchString(u.Hostname())
}

// GoogleConfig says which Google identity to get a token for.
type GoogleConfig struct {
	// Unset looks for application default credentials.
	CredentialsFile string
	// A service account to act as, by its email address.
	Impersonate string
	Scopes      []string
}

// Google keeps the access tokens of the identity cfg names. Tokens are asked
// for with client. The credentials are read again for every new token.
func Google(cfg GoogleConfig, client *http.Client) *Cached {
	// Some of the library's requests carry no context.
	bounded := *client
	bounded.Timeout = fetchTimeout
	return NewCached(func(ctx context.Context) (string, time.Duration, error) {
		return googleToken(context.WithValue(ctx, oauth2.HTTPClient, &bounded), cfg, &bounded)
	})
}

// googleCredentials is what is read of a credentials file before it is used.
type googleCredentials struct {
	Type           string `json:"type"`
	ProjectID      string `json:"project_id"`
	QuotaProjectID string `json:"quota_project_id"`
	UniverseDomain string `json:"universe_domain"`
	TokenURI       string `json:"token_uri"`
	TokenURL       string `json:"token_url"`
	TokenInfoURL   string `json:"token_info_url"`
	RevokeURL      string `json:"revoke_url"`
	Impersonation  string `json:"service_account_impersonation_url"`
	Source         *struct {
		URL           string          `json:"url"`
		EnvironmentID string          `json:"environment_id"`
		RegionURL     string          `json:"region_url"`
		SessionURL    string          `json:"imdsv2_session_token_url"`
		Executable    json.RawMessage `json:"executable"`
		Certificate   json.RawMessage `json:"certificate"`
	} `json:"credential_source"`
	SourceCredentials json.RawMessage `json:"source_credentials"`
}

var googleTypes = []google.CredentialsType{
	google.ServiceAccount, google.AuthorizedUser, google.ExternalAccount,
	google.ExternalAccountAuthorizedUser, google.ImpersonatedServiceAccount,
}

// The addresses the metadata service of an AWS machine answers on.
var awsMetadata = regexp.MustCompile(`^http://(169\.254\.169\.254|\[fd00:ec2::254\])/latest/(meta-data/iam/security-credentials|meta-data/placement/availability-zone|api/token)$`)

// parseGoogleCredentials reads a credentials file and refuses one that could
// run a program or send its secrets anywhere but to Google. nested is set for
// the credentials inside an impersonation.
func parseGoogleCredentials(data []byte, nested bool) (googleCredentials, error) {
	var c googleCredentials
	if json.Unmarshal(data, &c) != nil {
		return c, errors.New("the Google credentials file is not the JSON expected")
	}
	kind := google.CredentialsType(c.Type)
	if !slices.Contains(googleTypes, kind) || nested && kind == google.ImpersonatedServiceAccount {
		return c, errors.New("the Google credentials file is not of a supported type: service_account, authorized_user, external_account, external_account_authorized_user or impersonated_service_account (an OAuth client file is not credentials)")
	}
	if c.UniverseDomain != "" && c.UniverseDomain != "googleapis.com" {
		return c, errors.New("the Google credentials file names another universe_domain than googleapis.com, which is not supported")
	}
	for _, setting := range []struct{ name, value string }{
		{"token_uri", c.TokenURI},
		{"token_url", c.TokenURL},
		{"token_info_url", c.TokenInfoURL},
		{"revoke_url", c.RevokeURL},
		{"service_account_impersonation_url", c.Impersonation},
	} {
		if setting.value == "" {
			continue
		}
		if u, err := url.Parse(setting.value); err != nil || !GoogleEndpointTrusted(u) {
			return c, fmt.Errorf("the Google credentials file is refused: its %s is not a Google address", setting.name)
		}
	}
	if s := c.Source; s != nil {
		switch {
		case s.Executable != nil:
			return c, errors.New("the Google credentials file is refused: it runs a program to get its token, which is not supported")
		case s.Certificate != nil:
			return c, errors.New("the Google credentials file uses a certificate source, which is not supported")
		case s.EnvironmentID != "":
			for _, address := range []string{s.URL, s.RegionURL, s.SessionURL} {
				if address != "" && !awsMetadata.MatchString(address) {
					return c, errors.New("the Google credentials file is refused: an AWS address in it is not the AWS metadata service")
				}
			}
		}
	}
	if kind == google.ImpersonatedServiceAccount {
		source, err := parseGoogleCredentials(c.SourceCredentials, true)
		if err != nil {
			return c, err
		}
		c.ProjectID, c.QuotaProjectID = firstSet(c.ProjectID, source.ProjectID), firstSet(c.QuotaProjectID, source.QuotaProjectID)
	}
	return c, nil
}

func firstSet(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// googleCredentialsPath is the file to use: the given one, else the one
// GOOGLE_APPLICATION_CREDENTIALS names, else gcloud's if there is one. "" means
// there is none.
func googleCredentialsPath(file string) string {
	if file = firstSet(file, os.Getenv("GOOGLE_APPLICATION_CREDENTIALS")); file != "" {
		return file
	}
	dir := os.Getenv("APPDATA")
	if runtime.GOOS != "windows" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".config")
	}
	if dir == "" {
		return ""
	}
	path := filepath.Join(dir, "gcloud", "application_default_credentials.json")
	if _, err := os.Stat(path); err != nil { //nolint:gosec // gcloud's own file
		return ""
	}
	return path
}

func readGoogleCredentials(path string) ([]byte, googleCredentials, error) {
	var none googleCredentials
	// Before opening: a pipe would block.
	info, err := os.Stat(path) //nolint:gosec // the path is the operator's own setting
	if err == nil && (!info.Mode().IsRegular() || info.Size() > maxCredentialsFile) {
		return nil, none, errors.New("the Google credentials file is not a regular file of a usual size")
	}
	var data []byte
	if err == nil {
		data, err = os.ReadFile(path) //nolint:gosec // as above
	}
	if err != nil {
		var pathError *fs.PathError
		if errors.As(err, &pathError) {
			err = pathError.Err
		}
		return nil, none, fmt.Errorf("cannot read the Google credentials file: %w", err)
	}
	c, err := parseGoogleCredentials(data, false)
	return data, c, err
}

// GoogleProjects are the project and the quota project the credentials name,
// each "" if they name none. Nothing is asked over the network.
func GoogleProjects(credentialsFile string) (project, quota string) {
	path := googleCredentialsPath(credentialsFile)
	if path == "" {
		return "", ""
	}
	_, c, err := readGoogleCredentials(path)
	if err != nil {
		return "", ""
	}
	return c.ProjectID, c.QuotaProjectID
}

// GoogleMetadataProject is the project of the Google Cloud machine this runs
// on, "" elsewhere or with a credentials file.
func GoogleMetadataProject(ctx context.Context, credentialsFile string) string {
	if googleCredentialsPath(credentialsFile) != "" || !metadata.OnGCE() {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	project, err := metadata.ProjectIDWithContext(ctx)
	if err != nil {
		return ""
	}
	return project
}

func googleToken(ctx context.Context, cfg GoogleConfig, client *http.Client) (string, time.Duration, error) {
	scopes := cfg.Scopes
	if cfg.Impersonate != "" {
		scopes = []string{GoogleCloudScope}
	}
	source, err := googleSource(ctx, cfg.CredentialsFile, scopes)
	if err != nil {
		return "", 0, err
	}
	token, err := source.Token()
	if err != nil {
		return "", 0, googleTokenError(ctx, err)
	}
	if cfg.Impersonate != "" {
		return impersonate(ctx, client, token.AccessToken, cfg)
	}
	lifetime := 10 * time.Minute
	if !token.Expiry.IsZero() {
		lifetime = time.Until(token.Expiry)
	}
	return token.AccessToken, lifetime, nil
}

func googleSource(ctx context.Context, file string, scopes []string) (oauth2.TokenSource, error) {
	path := googleCredentialsPath(file)
	if path == "" {
		if !metadata.OnGCE() {
			return nil, errors.New("no Google credentials found: run gcloud auth application-default login, set Google.CredentialsFile or GOOGLE_APPLICATION_CREDENTIALS, or run on Google Cloud with a service account attached")
		}
		return google.ComputeTokenSource("", scopes...), nil
	}
	data, c, err := readGoogleCredentials(path)
	if err != nil {
		return nil, err
	}
	credentials, err := google.CredentialsFromJSONWithType(ctx, data, google.CredentialsType(c.Type), scopes...)
	if err != nil {
		return nil, errors.New("the Google credentials file is incomplete or wrong")
	}
	return credentials.TokenSource, nil
}

var (
	statusInError = regexp.MustCompile(`status code (\d{3})`)
	oauthCode     = regexp.MustCompile(`^[a-z_]{1,40}$`)
)

// googleTokenError says why no token was had. The library's errors repeat
// reply bodies, so none of their words are kept.
func googleTokenError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("no Google access token: %w", ctx.Err())
	}
	var network *url.Error
	if errors.As(err, &network) {
		return fmt.Errorf("no Google access token: cannot reach the token service: %w", network.Err)
	}
	var path *fs.PathError
	if errors.As(err, &path) {
		return fmt.Errorf("no Google access token: cannot read the subject token file the credentials name: %w", path.Err)
	}
	status, code := 0, ""
	var retrieve *oauth2.RetrieveError
	if errors.As(err, &retrieve) && retrieve.Response != nil {
		status = retrieve.Response.StatusCode
		if oauthCode.MatchString(retrieve.ErrorCode) {
			code = " " + retrieve.ErrorCode
		}
	} else if found := statusInError.FindStringSubmatch(err.Error()); found != nil {
		status, _ = strconv.Atoi(found[1])
	}
	switch {
	case status == http.StatusForbidden:
		return errors.New("no Google access token (403): for workload identity federation, grant the pool's identity roles/iam.workloadIdentityUser on the service account; for impersonation, roles/iam.serviceAccountTokenCreator")
	case status != 0:
		return fmt.Errorf("no Google access token (%d%s): the credentials may be expired or revoked (run gcloud auth application-default login again, or make a new key)", status, code)
	}
	return errors.New("no Google access token: check the credentials file and, on Google Cloud, the machine's service account")
}

// impersonate gets a token of the service account cfg names, as the identity
// whose token this is.
func impersonate(ctx context.Context, client *http.Client, token string, cfg GoogleConfig) (string, time.Duration, error) {
	body, err := json.Marshal(map[string]any{"scope": cfg.Scopes, "lifetime": impersonatedLifetime})
	if err != nil {
		return "", 0, err
	}
	address := GoogleIAMURL + "/projects/-/serviceAccounts/" + url.PathEscape(cfg.Impersonate) + ":generateAccessToken"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return "", 0, errors.New("cannot make the impersonation request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req) //nolint:gosec // a fixed Google address
	if err != nil {
		return "", 0, googleTokenError(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound:
		return "", 0, fmt.Errorf("cannot impersonate the service account (%d): check its address, grant the signed-in identity roles/iam.serviceAccountTokenCreator on it, and enable iamcredentials.googleapis.com", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return "", 0, fmt.Errorf("cannot impersonate the service account (%d)", resp.StatusCode)
	}
	var reply struct {
		AccessToken string    `json:"accessToken"`
		ExpireTime  time.Time `json:"expireTime"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, maxTokenFile)).Decode(&reply) != nil || reply.AccessToken == "" {
		return "", 0, errors.New("cannot impersonate the service account: the reply holds no token")
	}
	return reply.AccessToken, time.Until(reply.ExpireTime), nil
}
