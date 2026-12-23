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
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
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
	// GoogleEndpointTrusted tells whether secrets may be sent to u, the address
	// the credentials file's field names. Tests replace it.
	GoogleEndpointTrusted = googleEndpoint
)

// The whole address each field of a credentials file may name. A host is not
// enough: www.googleapis.com also takes uploads into anybody's Cloud Storage.
var googleAddresses = map[string]*regexp.Regexp{
	"token_uri":      regexp.MustCompile(`^(oauth2\.googleapis\.com/token|accounts\.google\.com/o/oauth2/token|www\.googleapis\.com/oauth2/v[34]/token)$`),
	"token_url":      regexp.MustCompile(`^sts(\.[a-z0-9-]+\.rep)?\.googleapis\.com/v1/(token|oauthtoken)$`),
	"token_info_url": regexp.MustCompile(`^sts(\.[a-z0-9-]+\.rep)?\.googleapis\.com/v1/introspect$`),
	"revoke_url":     regexp.MustCompile(`^sts(\.[a-z0-9-]+\.rep)?\.googleapis\.com/v1/revoke$`),
	"service_account_impersonation_url": regexp.MustCompile(
		`^iamcredentials\.googleapis\.com/v1/projects/-/serviceAccounts/[a-z0-9._-]+@[a-z0-9.-]+\.gserviceaccount\.com:generateAccessToken$`),
}

func googleEndpoint(field string, u *url.URL) bool {
	// RawPath is set when the path is escaped in an unusual way.
	if u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	address := googleAddresses[field]
	return address != nil && address.MatchString(strings.TrimSuffix(u.Host, ":443")+u.Path)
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

// googleCredentials is all of a credentials file that is used. The library is
// given this, written out again, never the file: it reads duplicate and
// differently cased names another way than the checks here would.
type googleCredentials struct {
	Type           string `json:"type"`
	ProjectID      string `json:"project_id,omitempty"`
	QuotaProjectID string `json:"quota_project_id,omitempty"`
	UniverseDomain string `json:"universe_domain,omitempty"`

	ClientEmail  string `json:"client_email,omitempty"`
	PrivateKeyID string `json:"private_key_id,omitempty"`
	PrivateKey   string `json:"private_key,omitempty"`
	TokenURI     string `json:"token_uri,omitempty"`

	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	RefreshToken string `json:"refresh_token,omitempty"`

	Audience         string `json:"audience,omitempty"`
	SubjectTokenType string `json:"subject_token_type,omitempty"`
	TokenURL         string `json:"token_url,omitempty"`
	TokenInfoURL     string `json:"token_info_url,omitempty"`
	RevokeURL        string `json:"revoke_url,omitempty"`
	Impersonation    string `json:"service_account_impersonation_url,omitempty"`
	Lifetime         *struct {
		Seconds int `json:"token_lifetime_seconds,omitempty"`
	} `json:"service_account_impersonation,omitempty"`
	Delegates     []string       `json:"delegates,omitempty"`
	WorkforceUser string         `json:"workforce_pool_user_project,omitempty"`
	Source        *googleSubject `json:"credential_source,omitempty"`

	SourceCredentials *googleCredentials `json:"source_credentials,omitempty"`
}

// googleSubject is where external_account credentials get their token.
type googleSubject struct {
	File            string            `json:"file,omitempty"`
	URL             string            `json:"url,omitempty"`
	Headers         map[string]string `json:"headers,omitempty"`
	Executable      json.RawMessage   `json:"executable,omitempty"`
	Certificate     json.RawMessage   `json:"certificate,omitempty"`
	EnvironmentID   string            `json:"environment_id,omitempty"`
	RegionURL       string            `json:"region_url,omitempty"`
	VerificationURL string            `json:"regional_cred_verification_url,omitempty"`
	SessionURL      string            `json:"imdsv2_session_token_url,omitempty"`
	Format          *struct {
		Type  string `json:"type,omitempty"`
		Field string `json:"subject_token_field_name,omitempty"`
	} `json:"format,omitempty"`
}

var googleTypes = []google.CredentialsType{
	google.ServiceAccount, google.AuthorizedUser, google.ExternalAccount,
	google.ExternalAccountAuthorizedUser, google.ImpersonatedServiceAccount,
}

var (
	// The addresses the metadata service of an AWS machine answers on.
	awsMetadata = regexp.MustCompile(`^http://(169\.254\.169\.254|\[fd00:ec2::254\])/latest/(meta-data/iam/security-credentials|meta-data/placement/availability-zone|api/token)$`)
	// The AWS request that proves who the machine is.
	awsVerification = regexp.MustCompile(`^https://sts(\.(\{region\}|[a-z0-9-]+))?\.amazonaws\.com(\.cn)?\?Action=GetCallerIdentity&Version=2011-06-15$`)
)

// subjectTokenURL tells whether a subject token may be fetched from address:
// over https, over http from this machine, or from Azure's identity service.
// Nothing else is asked of a link-local address, where cloud machines keep their
// secrets.
func subjectTokenURL(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err == nil && ip.Unmap().IsLinkLocalUnicast() {
		return (u.Scheme == "http" || u.Scheme == "https") && u.EscapedPath() == "/metadata/identity/oauth2/token"
	}
	local := strings.EqualFold(u.Hostname(), "localhost") || err == nil && ip.Unmap().IsLoopback()
	return u.Scheme == "https" || u.Scheme == "http" && local
}

// NetworkOrDevicePath tells a Windows share or device path, such as
// \\server\share, from a file's. Opening a share signs in to its server.
func NetworkOrDevicePath(path string) bool {
	path = strings.ReplaceAll(path, `\`, "/")
	return strings.HasPrefix(path, "//") || strings.HasPrefix(path, "/??/")
}

// repeatsName tells whether an object in data, which is JSON, has two names that
// differ at most in case.
func repeatsName(data []byte) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var value func() bool
	value = func() bool {
		token, err := d.Token()
		open, nested := token.(json.Delim)
		if err != nil || !nested {
			return err != nil
		}
		seen := map[string]bool{}
		for d.More() {
			if open == '{' {
				token, err := d.Token()
				name, ok := token.(string)
				// Upper first: the long s and the Kelvin sign match s and k.
				name = strings.ToLower(strings.ToUpper(name))
				if err != nil || !ok || seen[name] {
					return true
				}
				seen[name] = true
			}
			if value() {
				return true
			}
		}
		_, err = d.Token()
		return err != nil
	}
	return value()
}

// parseGoogleCredentials reads a credentials file and refuses one that could
// run a program or send its secrets anywhere but to Google.
func parseGoogleCredentials(data []byte) (googleCredentials, error) {
	var c googleCredentials
	if json.Unmarshal(data, &c) != nil {
		return c, errors.New("the Google credentials file is not the JSON expected")
	}
	if repeatsName(data) {
		return c, errors.New("the Google credentials file is refused: it has a setting more than once")
	}
	return c, checkGoogleCredentials(&c, false)
}

// checkGoogleCredentials checks c, and drops what its type does not use. nested
// is set for the credentials inside an impersonation.
func checkGoogleCredentials(c *googleCredentials, nested bool) error {
	kind := google.CredentialsType(c.Type)
	if !slices.Contains(googleTypes, kind) || nested && kind == google.ImpersonatedServiceAccount {
		return errors.New("the Google credentials file is not of a supported type: service_account, authorized_user, external_account, external_account_authorized_user or impersonated_service_account (an OAuth client file is not credentials)")
	}
	if c.UniverseDomain != "" && c.UniverseDomain != "googleapis.com" {
		return errors.New("the Google credentials file names another universe_domain than googleapis.com, which is not supported")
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
		if u, err := url.Parse(setting.value); err != nil || !GoogleEndpointTrusted(setting.name, u) {
			return fmt.Errorf("the Google credentials file is refused: its %s is not a Google address", setting.name)
		}
	}
	if err := checkGoogleSubject(c.Source, kind == google.ExternalAccount); err != nil {
		return err
	}
	if kind != google.ImpersonatedServiceAccount {
		c.SourceCredentials = nil
		return nil
	}
	source := c.SourceCredentials
	if source == nil {
		return errors.New("the Google credentials file is incomplete or wrong: it has no source_credentials")
	}
	if err := checkGoogleCredentials(source, true); err != nil {
		return err
	}
	c.ProjectID, c.QuotaProjectID = firstSet(c.ProjectID, source.ProjectID), firstSet(c.QuotaProjectID, source.QuotaProjectID)
	return nil
}

func checkGoogleSubject(s *googleSubject, required bool) error {
	switch {
	case s == nil && !required:
		return nil
	case s != nil && s.Executable != nil:
		return errors.New("the Google credentials file is refused: it runs a program to get its token, which is not supported")
	case s != nil && s.Certificate != nil:
		return errors.New("the Google credentials file uses a certificate source, which is not supported")
	case s == nil || s.File == "" && s.URL == "" && s.EnvironmentID == "":
		return errors.New("the Google credentials file is incomplete or wrong: its credential_source names no file, url or AWS environment_id")
	case NetworkOrDevicePath(s.File):
		return errors.New("the Google credentials file is refused: its credential_source.file is a network share or device path")
	case s.VerificationURL != "" && !awsVerification.MatchString(s.VerificationURL):
		return errors.New("the Google credentials file is refused: its AWS regional_cred_verification_url is not the AWS token service")
	case s.EnvironmentID != "":
		// The library takes any other for a file or URL source.
		if s.EnvironmentID != "aws1" {
			return errors.New("the Google credentials file is refused: its environment_id is not aws1, the one AWS version supported")
		}
		for _, address := range []string{s.URL, s.RegionURL, s.SessionURL} {
			if address != "" && !awsMetadata.MatchString(address) {
				return errors.New("the Google credentials file is refused: an AWS address in it is not the AWS metadata service")
			}
		}
	case s.URL != "" && !subjectTokenURL(s.URL):
		return errors.New("the Google credentials file is refused: its credential_source.url must be https, or http to this machine, or Azure's identity service")
	}
	return nil
}

// checkSubjectFiles refuses a subject token file the library would hang on or
// read without end.
//
// shortcut: the library opens the file again itself; give it the token through a
// SubjectTokenSupplier if the file could be swapped in between.
func checkSubjectFiles(c *googleCredentials) error {
	if c.SourceCredentials != nil {
		return checkSubjectFiles(c.SourceCredentials)
	}
	if c.Source == nil || c.Source.File == "" || c.Source.EnvironmentID != "" {
		return nil
	}
	info, err := os.Stat(c.Source.File) //nolint:gosec // checked above to be no share or device path
	var pathError *fs.PathError
	switch {
	case errors.As(err, &pathError):
		return fmt.Errorf("no Google access token: cannot read the subject token file the credentials name: %w", pathError.Err)
	case err != nil || !info.Mode().IsRegular() || info.Size() > maxTokenFile:
		return errors.New("no Google access token: the subject token file the credentials name is not a regular file of a usual size")
	}
	return nil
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

// readGoogleCredentials reads the file googleCredentialsPath finds for file.
func readGoogleCredentials(file string) (googleCredentials, error) {
	var none googleCredentials
	// Only a named file: a redirected gcloud folder may well be on a share.
	if NetworkOrDevicePath(firstSet(file, os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"))) {
		return none, errors.New("the Google credentials file is on a network share or device path: use a local file")
	}
	path := googleCredentialsPath(file)
	// Before opening: a pipe would block.
	info, err := os.Stat(path) //nolint:gosec // the path is the operator's own setting
	if err == nil && (!info.Mode().IsRegular() || info.Size() > maxCredentialsFile) {
		return none, errors.New("the Google credentials file is not a regular file of a usual size")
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
		return none, fmt.Errorf("cannot read the Google credentials file: %w", err)
	}
	return parseGoogleCredentials(data)
}

// GoogleProjects are the project and the quota project the credentials name,
// each "" if they name none. Nothing is asked over the network.
func GoogleProjects(credentialsFile string) (project, quota string) {
	if googleCredentialsPath(credentialsFile) == "" {
		return "", ""
	}
	c, err := readGoogleCredentials(credentialsFile)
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
	var token string
	var lifetime time.Duration
	var err error
	if googleCredentialsPath(cfg.CredentialsFile) == "" {
		token, lifetime, err = metadataToken(ctx, scopes)
	} else {
		token, lifetime, err = fileToken(ctx, cfg.CredentialsFile, scopes)
	}
	if err != nil || cfg.Impersonate == "" {
		return token, lifetime, err
	}
	return impersonate(ctx, client, token, cfg)
}

// metadataToken is a token of the Google Cloud machine's service account. The
// library's own source for it takes no context.
func metadataToken(ctx context.Context, scopes []string) (string, time.Duration, error) {
	if !metadata.OnGCEWithContext(ctx) {
		return "", 0, errors.New("no Google credentials found: run gcloud auth application-default login, set Google.CredentialsFile or GOOGLE_APPLICATION_CREDENTIALS, or run on Google Cloud with a service account attached")
	}
	query := url.Values{"scopes": {strings.Join(scopes, ",")}}
	raw, err := metadata.GetWithContext(ctx, "instance/service-accounts/default/token?"+query.Encode())
	if err != nil {
		return "", 0, googleTokenError(ctx, err)
	}
	var reply struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if json.Unmarshal([]byte(raw), &reply) != nil || reply.AccessToken == "" || reply.ExpiresIn <= 0 {
		return "", 0, errors.New("no Google access token: the metadata server's reply holds none")
	}
	return reply.AccessToken, time.Duration(reply.ExpiresIn) * time.Second, nil
}

// fileToken is a token of the identity in a credentials file.
func fileToken(ctx context.Context, file string, scopes []string) (string, time.Duration, error) {
	c, err := readGoogleCredentials(file)
	if err != nil {
		return "", 0, err
	}
	if err := checkSubjectFiles(&c); err != nil {
		return "", 0, err
	}
	// Only what was checked.
	data, err := json.Marshal(c) //nolint:gosec // the secrets go only to the library, in memory
	if err != nil {
		return "", 0, errors.New("the Google credentials file is incomplete or wrong")
	}
	credentials, err := google.CredentialsFromJSONWithType(ctx, data, google.CredentialsType(c.Type), scopes...)
	if err != nil {
		return "", 0, errors.New("the Google credentials file is incomplete or wrong")
	}
	token, err := credentials.TokenSource.Token()
	if err != nil {
		return "", 0, googleTokenError(ctx, err)
	}
	lifetime := 10 * time.Minute
	if !token.Expiry.IsZero() {
		lifetime = time.Until(token.Expiry)
	}
	return token.AccessToken, lifetime, nil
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
	if u, err := url.Parse(address); err != nil || !GoogleEndpointTrusted("service_account_impersonation_url", u) {
		return "", 0, errors.New("cannot impersonate the service account: its address makes a request that is not a Google address")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return "", 0, errors.New("cannot make the impersonation request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req) //nolint:gosec // checked above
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
