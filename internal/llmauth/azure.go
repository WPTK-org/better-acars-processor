package llmauth

import (
	"bytes"
	"context"
	"crypto"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"software.sslmate.com/src/go-pkcs12"
)

// The ways to get a Microsoft Entra ID token.
const (
	AzureClientSecret      = "secret"
	AzureClientCertificate = "certificate"
	AzureManagedIdentity   = "managed-identity"
	AzureWorkloadIdentity  = "workload-identity"
	AzureDefault           = "default"
)

// Larger than any certificate with its chain and key.
const maxCertificateFile = 1 << 20

// AzureCredential is who asks Entra ID for a token, and for what.
type AzureCredential struct {
	Method                               string
	TenantID, ClientID, ResourceID       string
	ClientSecret                         string
	CertificateFile, CertificatePassword string
	FederatedTokenFile                   string
	Scope                                string
	// public, usgovernment, china, or unset. Unset is public for a client secret
	// or certificate; for workload identity and the default chain the SDK takes
	// AZURE_AUTHORITY_HOST, or else public.
	Cloud string
}

// AzureToken gets tokens with client, one fetch at a time, as Cached calls it.
// The default chain's credential is kept once it has given a token, so that it
// stays with the identity it first signed in as. The others are made for each
// fetch: azidentity keeps a credential's tokens, so a kept one would give back
// one the service refused, and a replaced file would not be read again.
func AzureToken(c AzureCredential, client *http.Client) Fetch {
	var kept azcore.TokenCredential
	// Held while a PFX file is decoded.
	decoding := make(chan struct{}, 1)
	return func(ctx context.Context) (string, time.Duration, error) {
		credential := kept
		if credential == nil {
			var err error
			if credential, err = c.credential(ctx, client, decoding); err != nil {
				return "", 0, fmt.Errorf("cannot sign in to Entra ID: %w", err)
			}
		}
		start := time.Now()
		token, err := credential.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{c.Scope}})
		if err != nil {
			return "", 0, azureError(ctx, c.Method, err)
		}
		if c.Method == AzureDefault {
			kept = credential
		}
		return token.Token, token.ExpiresOn.Sub(start), nil
	}
}

func (c AzureCredential) credential(ctx context.Context, client *http.Client, decoding chan struct{}) (azcore.TokenCredential, error) {
	options := azcore.ClientOptions{Transport: client}
	name := c.Cloud
	// A variable left in the environment does not move a secret or a
	// certificate's assertion to another sign-in address.
	if name == "" && (c.Method == AzureClientSecret || c.Method == AzureClientCertificate) {
		name = "public"
	}
	switch name {
	case "public":
		options.Cloud = cloud.AzurePublic
	case "usgovernment":
		options.Cloud = cloud.AzureGovernment
	case "china":
		options.Cloud = cloud.AzureChina
	}
	switch c.Method {
	case AzureClientSecret:
		return azidentity.NewClientSecretCredential(c.TenantID, c.ClientID, c.ClientSecret,
			&azidentity.ClientSecretCredentialOptions{ClientOptions: options})
	case AzureClientCertificate:
		certificates, key, err := readCertificate(ctx, decoding, c.CertificateFile, c.CertificatePassword)
		if err != nil {
			return nil, err
		}
		// With the chain sent, a certificate trusted by its subject name and
		// issuer works too.
		return azidentity.NewClientCertificateCredential(c.TenantID, c.ClientID, certificates, key,
			&azidentity.ClientCertificateCredentialOptions{ClientOptions: options, SendCertificateChain: true})
	case AzureManagedIdentity:
		managed := &azidentity.ManagedIdentityCredentialOptions{ClientOptions: options}
		switch {
		case c.ClientID != "":
			managed.ID = azidentity.ClientID(c.ClientID)
		case c.ResourceID != "":
			managed.ID = azidentity.ResourceID(c.ResourceID)
		}
		return azidentity.NewManagedIdentityCredential(managed)
	case AzureWorkloadIdentity:
		if c.FederatedTokenFile != "" {
			// azidentity reads it too, but its errors name the path.
			if _, err := File(c.FederatedTokenFile).Token(ctx); err != nil {
				return nil, fmt.Errorf("FederatedTokenFile: %w", err)
			}
		}
		// What is unset is taken from the variables AKS sets.
		return azidentity.NewWorkloadIdentityCredential(&azidentity.WorkloadIdentityCredentialOptions{
			ClientOptions: options, TenantID: c.TenantID, ClientID: c.ClientID, TokenFilePath: c.FederatedTokenFile,
		})
	case AzureDefault:
		return azidentity.NewDefaultAzureCredential(&azidentity.DefaultAzureCredentialOptions{
			ClientOptions: options, TenantID: c.TenantID,
		})
	}
	return nil, errors.New("unknown way to sign in")
}

// readCertificate reads a PEM file, or a PFX (PKCS #12) one with its password.
// azidentity's own parser does not read the PFX files current tools write.
func readCertificate(ctx context.Context, decoding chan struct{}, path, password string) ([]*x509.Certificate, crypto.PrivateKey, error) {
	fail := func(err error) error {
		var pathError *fs.PathError
		if errors.As(err, &pathError) {
			err = pathError.Err
		}
		return fmt.Errorf("cannot read the certificate file: %w", err)
	}
	if err := checkPath(path); err != nil {
		return nil, nil, fail(err)
	}
	// Before opening: a pipe would block.
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, fail(err)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("the certificate file is not a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, fail(err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxCertificateFile))
	if err != nil {
		return nil, nil, fail(err)
	}
	bad := errors.New("the certificate file is not a PEM file with a certificate and an unencrypted private key, " +
		"or a PFX file that CertificatePassword opens")
	if bytes.Contains(data, []byte("-----BEGIN ")) {
		certificates, key, err := azidentity.ParseCertificates(data, nil)
		if err != nil || len(certificates) == 0 || key == nil {
			return nil, nil, bad
		}
		return certificates, key, nil
	}
	certificates, key, err := decodePFX(ctx, decoding, data, password)
	switch {
	case errors.Is(err, errSlowPFX):
		return nil, nil, err
	case err != nil:
		return nil, nil, bad
	}
	return certificates, key, nil
}

var errSlowPFX = errors.New("the certificate file took too long to open: it asks for an absurd number of " +
	"password rounds, so export it again")

// decodePFX waits no longer than ctx allows. The file says how many rounds its
// password takes, and pkcs12 has no way to limit or stop them, so a decode left
// behind runs to its end, and no other starts before then.
func decodePFX(ctx context.Context, decoding chan struct{}, data []byte, password string) ([]*x509.Certificate, crypto.PrivateKey, error) {
	select {
	case decoding <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, errSlowPFX
	}
	var certificates []*x509.Certificate
	var key crypto.PrivateKey
	var err error
	done := make(chan struct{})
	go func() {
		defer func() { <-decoding }()
		defer close(done)
		var leaf *x509.Certificate
		var others []*x509.Certificate
		if key, leaf, others, err = pkcs12.DecodeChain(data, password); err == nil {
			certificates = append([]*x509.Certificate{leaf}, others...)
		}
	}()
	select {
	case <-done:
		return certificates, key, err
	case <-ctx.Done():
		return nil, nil, errSlowPFX
	}
}

// The codes Entra ID gives, which hold nothing of the request.
var entraCode = regexp.MustCompile(`AADSTS[0-9]{4,7}`)

var entraHints = map[string]string{
	"AADSTS7000215": "the client secret is wrong: use the secret's value, not its ID",
	"AADSTS7000222": "the client secret has expired",
	"AADSTS700016":  "no application with that ClientID is in the tenant",
	"AADSTS90002":   "the tenant is not found: check TenantID and Cloud",
	"AADSTS700027":  "the certificate or assertion is not accepted: check that the certificate is uploaded to the application",
	"AADSTS70021":   "no federated credential matches the token's issuer, subject and audience",
	"AADSTS700213":  "no federated credential matches the token's issuer, subject and audience",
	"AADSTS500011":  "the Scope's resource is not known to the tenant: check Scope and Cloud",
}

var methodHints = map[string]string{ //nolint:gosec // words, not credentials
	AzureClientSecret:      "check TenantID, ClientID and ClientSecret",
	AzureClientCertificate: "check TenantID, ClientID and the certificate",
	AzureManagedIdentity:   "check that this Azure resource has a managed identity, and ClientID or ResourceID for a user-assigned one",
	AzureWorkloadIdentity:  "check the pod's service account, the federated credential, TenantID and ClientID",
	AzureDefault:           "no credential of the default chain worked: set the AZURE_ variables, use a managed identity or run az login",
}

// azureError says why without the SDK's words, which hold the reply.
func azureError(ctx context.Context, method string, err error) error {
	parts := []string{"Entra ID gave no token"}
	var failed *azidentity.AuthenticationFailedError
	if errors.As(err, &failed) && failed.RawResponse != nil {
		parts[0] += fmt.Sprintf(" (status %d)", failed.RawResponse.StatusCode)
	}
	codes := entraCode.FindAllString(err.Error(), -1)
	slices.Sort(codes)
	codes = slices.Compact(codes)
	hint := methodHints[method]
	for _, code := range codes {
		if known := entraHints[code]; known != "" {
			hint = known
		}
	}
	if len(codes) > 0 {
		parts = append(parts, strings.Join(codes, " "))
	}
	var network net.Error
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		parts = append(parts, "the token endpoint did not answer in time")
	case errors.As(err, &network):
		parts = append(parts, "the token endpoint could not be reached")
	}
	return errors.New(strings.Join(append(parts, hint), ": "))
}
