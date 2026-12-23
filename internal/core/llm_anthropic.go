package core

import (
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
)

// The sign-ins of Anthropic's API and OpenAI's that need no lasting key.

// LLMAnthropic is how to sign in to Anthropic with Auth anthropicfederation or
// antcli.
type LLMAnthropic struct {
	// For anthropicfederation: the federation rule, fdrl_...
	FederationRuleID string `json:",omitempty" default:""`
	// For anthropicfederation: your organization's ID.
	OrganizationID string `json:",omitempty" default:""`
	// Optional: the rule's service account, svac_...
	ServiceAccountID string `json:",omitempty" default:""`
	// The workspace, wrkspc_..., needed when the rule covers more than one.
	WorkspaceID string `json:",omitempty" default:""`
	// For anthropicfederation: a file that holds the JWT of your identity provider. It is read for every exchange. A relative path starts at the config file's folder.
	IdentityTokenFile string `json:",omitempty" path:"true" default:""`
	// For antcli: the ant profile. Unset means ant's active one.
	Profile string `json:",omitempty" default:""`
}

// LLMOpenAI is how to sign in to OpenAI with Auth openaifederation.
type LLMOpenAI struct {
	// The workload identity provider's ID.
	IdentityProviderID string `json:",omitempty" default:""`
	// The service account's ID.
	ServiceAccountID string `json:",omitempty" default:""`
	// A file that holds the JWT of your identity provider. It is read for every exchange. A relative path starts at the config file's folder.
	SubjectTokenFile string `json:",omitempty" path:"true" default:""`
}

// Where identity tokens are sent. They are not settings, so that a config cannot
// send one elsewhere. Tests replace them.
var (
	anthropicTokenURL = "https://api.anthropic.com/v1/oauth/token" //nolint:gosec // an address
	openAITokenURL    = "https://auth.openai.com/oauth/token"      //nolint:gosec // an address
)

// The sources of access tokens, by their settings, for the whole program: two
// that exchanged the same identity token would be refused the second time.
var llmSources sync.Map

func sharedSource(source func() llmauth.TokenSource, settings ...any) llmauth.TokenSource {
	key := fmt.Sprintf("%q", settings)
	if found, ok := llmSources.Load(key); ok {
		return found.(llmauth.TokenSource)
	}
	found, _ := llmSources.LoadOrStore(key, source())
	return found.(llmauth.TokenSource)
}

// tokenOnly checks what every sign-in with a fetched token needs: its provider,
// so that the token goes to no other service by mistake, and no key.
func tokenOnly(e LLMEndpoint, provider string) error {
	switch {
	case e.Provider != provider:
		return fmt.Errorf("with Auth: %s, set Provider: %s", e.Auth, provider)
	case e.APIKey != "" || e.APIKeyFile != "":
		return fmt.Errorf("with Auth: %s, remove APIKey and APIKeyFile", e.Auth)
	}
	return nil
}

var anthropicFederation = llmAuthMethod{
	check: func(e LLMEndpoint) error {
		if a := e.Anthropic; a.FederationRuleID == "" || a.OrganizationID == "" || a.IdentityTokenFile == "" {
			return errors.New("with Auth: anthropicfederation, set Anthropic.FederationRuleID, OrganizationID and IdentityTokenFile")
		}
		return tokenOnly(e, "anthropic")
	},
	new: func(e LLMEndpoint, client *http.Client) (llmauth.Authorizer, error) {
		a := e.Anthropic
		source := sharedSource(func() llmauth.TokenSource {
			body := map[string]string{
				"grant_type":         "urn:ietf:params:oauth:grant-type:jwt-bearer",
				"federation_rule_id": a.FederationRuleID,
				"organization_id":    a.OrganizationID,
			}
			for name, value := range map[string]string{"service_account_id": a.ServiceAccountID, "workspace_id": a.WorkspaceID} {
				if value != "" {
					body[name] = value
				}
			}
			return llmauth.NewFederated(llmauth.Exchange{
				Client: client, URL: anthropicTokenURL,
				Header:            map[string]string{"anthropic-beta": "oauth-2025-04-20,oidc-federation-2026-04-01", "User-Agent": WebhookUserAgent},
				IdentityTokenFile: a.IdentityTokenFile, Body: body, JWTField: "assertion",
				Hint: "check the Anthropic settings, and the authentication history in the Claude Console; an identity token with a jti is accepted once",
			})
		}, "anthropic", anthropicTokenURL, e.MessageTextLeavesThisMachine, a)
		return llmauth.New(llmauth.Bearer, source), nil
	},
}

var antCLI = llmAuthMethod{
	check: func(e LLMEndpoint) error {
		if !llmauth.ValidAntProfile(e.Anthropic.Profile) {
			return errors.New("Anthropic.Profile is a name of letters, digits, dots, hyphens and underscores, not starting with a sign")
		}
		return tokenOnly(e, "anthropic")
	},
	new: func(e LLMEndpoint, _ *http.Client) (llmauth.Authorizer, error) {
		profile := e.Anthropic.Profile
		source := sharedSource(func() llmauth.TokenSource { return llmauth.NewAntCLI(profile) }, "antcli", profile)
		return llmauth.New(llmauth.Bearer, source), nil
	},
}

var openAIFederation = llmAuthMethod{
	check: func(e LLMEndpoint) error {
		if o := e.OpenAI; o.IdentityProviderID == "" || o.ServiceAccountID == "" || o.SubjectTokenFile == "" {
			return errors.New("with Auth: openaifederation, set OpenAI.IdentityProviderID, ServiceAccountID and SubjectTokenFile")
		}
		return tokenOnly(e, "openai")
	},
	new: func(e LLMEndpoint, client *http.Client) (llmauth.Authorizer, error) {
		o := e.OpenAI
		source := sharedSource(func() llmauth.TokenSource {
			return llmauth.NewFederated(llmauth.Exchange{
				Client: client, URL: openAITokenURL,
				Header:            map[string]string{"User-Agent": WebhookUserAgent},
				IdentityTokenFile: o.SubjectTokenFile, JWTField: "subject_token",
				Body: map[string]string{ //nolint:gosec // names of token types, not credentials
					"grant_type":           "urn:ietf:params:oauth:grant-type:token-exchange",
					"subject_token_type":   "urn:ietf:params:oauth:token-type:jwt",
					"identity_provider_id": o.IdentityProviderID,
					"service_account_id":   o.ServiceAccountID,
				},
				Hint: "check the OpenAI settings and the workload identity mapping",
			})
		}, "openai", openAITokenURL, e.MessageTextLeavesThisMachine, o)
		return llmauth.New(llmauth.Bearer, source), nil
	},
}
