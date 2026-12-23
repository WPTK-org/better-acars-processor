package core

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"os"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
)

// llmAuthMethod is one way to sign in, by the name Auth takes.
type llmAuthMethod struct {
	// check reports settings the method lacks. It does not repeat a value.
	check func(e LLMEndpoint) error
	// new signs the endpoint's requests. A method that has to ask for a token
	// does so with client, which keeps to MessageTextLeavesThisMachine.
	new func(e LLMEndpoint, client *http.Client) (llmauth.Authorizer, error)
}

var errTwoKeys = errors.New("set APIKey or APIKeyFile, not both")

var llmAuthMethods = map[string]llmAuthMethod{
	"": {
		check: func(e LLMEndpoint) error {
			if e.APIKey != "" && e.APIKeyFile != "" {
				return errTwoKeys
			}
			return nil
		},
		new: keyAuth,
	},
	"apikey": {
		check: func(e LLMEndpoint) error {
			switch {
			case e.APIKey != "" && e.APIKeyFile != "":
				return errTwoKeys
			case e.APIKey == "" && e.APIKeyFile == "" && (e.Provider != "bedrock" || os.Getenv(bedrockKeyVariable) == ""):
				return errors.New("with Auth: apikey, set APIKey or APIKeyFile")
			}
			return nil
		},
		new: keyAuth,
	},
	"tokenfile": {
		check: func(e LLMEndpoint) error {
			switch {
			case e.APIKeyFile == "":
				return errors.New("with Auth: tokenfile, set APIKeyFile")
			case e.APIKey != "":
				return errTwoKeys
			}
			return nil
		},
		new: func(e LLMEndpoint, _ *http.Client) (llmauth.Authorizer, error) {
			return llmauth.New(llmauth.Bearer, llmauth.File(e.APIKeyFile)), nil
		},
	},
	"sigv4": {
		check: func(e LLMEndpoint) error {
			switch {
			case e.Provider != "bedrock":
				return errors.New("set Provider: bedrock to use Auth: sigv4")
			case e.APIKey != "" || e.APIKeyFile != "":
				return errors.New("with Auth: sigv4, set no APIKey or APIKeyFile")
			}
			return nil
		},
		new: bedrockSigV4,
	},
	"none": {
		check: func(LLMEndpoint) error { return nil },
		new:   func(LLMEndpoint, *http.Client) (llmauth.Authorizer, error) { return llmauth.None{}, nil },
	},
}

// keyAuth sends the API key in the provider's header, if there is one.
func keyAuth(e LLMEndpoint, client *http.Client) (llmauth.Authorizer, error) {
	header := cmp.Or(llmProviders[e.Provider].keyHeader, llmauth.Bearer)
	switch {
	case e.APIKeyFile != "":
		return llmauth.New(header, llmauth.File(e.APIKeyFile)), nil
	case e.APIKey != "":
		return llmauth.New(header, llmauth.Key(e.APIKey)), nil
	case e.Provider == "bedrock":
		return bedrockAuth(e, client)
	}
	return llmauth.None{}, nil
}

func newAuthorizer(e LLMEndpoint, client *http.Client) (llmauth.Authorizer, error) {
	method, ok := llmAuthMethods[e.Auth]
	if !ok {
		return nil, errors.New("unknown Auth")
	}
	return method.new(e, client)
}

// authorizer is the one kept for the endpoint's settings.
func (st *llmState) authorizer(e LLMEndpoint) (llmauth.Authorizer, error) {
	// Steps that differ in their prompts alone share one.
	e.UserPrompt, e.SystemPrompt = "", ""
	settings, err := json.Marshal(e) //nolint:gosec // it is only hashed
	if err != nil {
		return nil, err
	}
	key := sha256.Sum256(settings)
	st.lock.Lock()
	defer st.lock.Unlock()
	if auth, ok := st.auths[key]; ok {
		return auth, nil
	}
	auth, err := newAuthorizer(e, st.clients[e.MessageTextLeavesThisMachine])
	if err == nil {
		st.auths[key] = auth
	}
	return auth, err
}
