package core

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
	"github.com/aws/aws-sdk-go-v2/config"
)

// What Amazon Bedrock needs of its own: the Region and address, the ways to
// sign in and which of its two APIs a model is asked through. The bodies of the
// Converse API are in llm_converse.go.

// LLMAWS is the AWS settings of an endpoint whose Provider is bedrock.
type LLMAWS struct {
	// The AWS Region, such as us-east-1. Unset means the one in a Model that is an ARN, AWS_REGION, AWS_DEFAULT_REGION or the profile's.
	Region string `json:",omitempty" default:""`
	// A profile of the shared AWS config and credentials files, SSO profiles included. Unset means the SDK's own choice.
	Profile string `json:",omitempty" default:""`
	// An access key to sign with, with SecretAccessKey. Unset uses the SDK's default chain.
	AccessKeyID string `json:",omitempty" secret:"true" default:""`
	// The secret of AccessKeyID.
	SecretAccessKey string `json:",omitempty" secret:"true" default:""`
	// The session token of temporary keys.
	SessionToken string `json:",omitempty" secret:"true" default:""`
	// A role to assume, and ask Bedrock as.
	RoleARN string `json:",omitempty" default:""`
	// The external ID the role's trust policy asks for, if it asks for one.
	ExternalID string `json:",omitempty" default:""`
}

// Secrets are the AWS settings that may be written as file:PATH and are kept
// out of the log.
func (a *LLMAWS) Secrets() []SecretSetting {
	return []SecretSetting{
		{Name: "AWS.AccessKeyID", Value: &a.AccessKeyID},
		{Name: "AWS.SecretAccessKey", Value: &a.SecretAccessKey},
		{Name: "AWS.SessionToken", Value: &a.SessionToken},
	}
}

// The environment variable of a Bedrock API key, which AWS's own tools read.
const bedrockKeyVariable = "AWS_BEARER_TOKEN_BEDROCK" //nolint:gosec // a name

const (
	apiChat     = "chat"
	apiConverse = "converse"
)

var awsRegion = regexp.MustCompile(`^[a-z]{2,8}(-[a-z]+)+-[0-9]{1,2}$`)

// The profile's Region, which is asked for often and read from files.
var profileRegions sync.Map

// awsRegion is the Region the endpoint is asked in, or "" if none is known.
func (e LLMEndpoint) awsRegion() string {
	region := e.AWS.Region
	if arn := strings.Split(e.Model, ":"); region == "" && len(arn) > 5 && arn[0] == "arn" {
		region = arn[3]
	}
	region = cmp.Or(region, os.Getenv("AWS_REGION"), os.Getenv("AWS_DEFAULT_REGION"), profileRegion(e.AWS.Profile))
	// It goes into the host name.
	if !awsRegion.MatchString(region) {
		return ""
	}
	return region
}

func profileRegion(profile string) string {
	key := strings.Join([]string{profile, os.Getenv("AWS_PROFILE"), os.Getenv("AWS_CONFIG_FILE")}, "\x00")
	if region, ok := profileRegions.Load(key); ok {
		return region.(string)
	}
	var options []func(*config.LoadOptions) error
	if profile != "" {
		options = append(options, config.WithSharedConfigProfile(profile))
	}
	// Reads files and the environment only.
	loaded, err := config.LoadDefaultConfig(context.Background(), options...)
	if err != nil {
		return ""
	}
	profileRegions.Store(key, loaded.Region)
	return loaded.Region
}

// bedrockURL is the address used when URL is unset.
func bedrockURL(e LLMEndpoint) string {
	region := e.awsRegion()
	if region == "" {
		return ""
	}
	address := "https://bedrock-runtime." + region + ".amazonaws.com"
	if strings.HasPrefix(region, "cn-") {
		address += ".cn"
	}
	if e.bedrockAPI() == apiChat {
		address += "/openai/v1"
	}
	return address
}

// bedrockHost tells whether host is a Bedrock endpoint of AWS.
func bedrockHost(host string) bool {
	return strings.Contains(host, "bedrock") &&
		(strings.HasSuffix(host, ".amazonaws.com") || strings.HasSuffix(host, ".amazonaws.com.cn") || strings.HasSuffix(host, ".api.aws"))
}

// bedrockEndpoint matches the names of Bedrock's own endpoints, VPC endpoints
// included. Much else is under amazonaws.com that anyone can have.
var bedrockEndpoint = regexp.MustCompile(`^(vpce-[0-9a-z-]+\.)?bedrock-(runtime|mantle)(-fips)?\.[a-z]{2,8}(-[a-z]+)+-[0-9]{1,2}(\.vpce)?\.(amazonaws\.com(\.cn)?|api\.aws)$`)

// Tests set it, to stand a server of their own in for AWS.
var awsTrustsLoopback bool

// checkAWSAddress refuses to send this machine's AWS identity, or the key in
// its environment, anywhere but to Bedrock over https, whatever URL says.
func checkAWSAddress(base string) error {
	u, err := url.Parse(base)
	if err == nil && u.Scheme == "https" && u.User == nil && bedrockEndpoint.MatchString(strings.ToLower(u.Hostname())) {
		return nil
	}
	if err == nil && awsTrustsLoopback {
		if ip, ipErr := netip.ParseAddr(u.Hostname()); ipErr == nil && ip.IsLoopback() {
			return nil
		}
	}
	return errAWSAddress
}

var errAWSAddress = errors.New("AWS credentials and " + bedrockKeyVariable +
	" are only sent to Bedrock's own https addresses: remove URL, or set APIKey for another address")

// The prefixes of cross-Region inference profile ids.
var bedrockGeographies = []string{"apac", "au", "ca", "eu", "global", "in", "jp", "us", "us-gov"}

// bedrockModel is the foundation model's id in a model id, an inference profile
// id or their ARNs, or "" for an ARN that does not name it, such as an
// application inference profile's.
func bedrockModel(model string) string {
	if strings.HasPrefix(model, "arn:") {
		// arn:aws:bedrock:REGION:ACCOUNT:KIND/ID, where ID may hold a colon.
		parts := strings.SplitN(model, ":", 6)
		kind, id, _ := strings.Cut(parts[len(parts)-1], "/")
		if kind != "foundation-model" && kind != "inference-profile" {
			return ""
		}
		model = id
	}
	if geography, rest, ok := strings.Cut(model, "."); ok && slices.Contains(bedrockGeographies, geography) {
		return rest
	}
	return model
}

// The models that Bedrock serves through its OpenAI chat completions API. The
// others, and those not known, are asked through Converse, which serves nearly
// all of them.
var bedrockChatModels = []string{
	"deepseek.v3", "google.gemma-3", "google.gemma-4", "minimax.", "mistral.devstral", "mistral.magistral",
	"mistral.ministral", "mistral.mistral-large-3", "mistral.voxtral", "moonshotai.kimi-k2.5", "moonshotai.kimi-k3",
	"nvidia.", "openai.", "qwen.", "writer.palmyra-vision", "xai.", "zai.",
}

func isBedrockChatModel(base string) bool {
	return slices.ContainsFunc(bedrockChatModels, func(prefix string) bool { return strings.HasPrefix(base, prefix) })
}

// bedrockAPI is API, or else what the model takes.
func (e LLMEndpoint) bedrockAPI() string {
	switch {
	case e.API != "":
		return e.API
	case isBedrockChatModel(bedrockModel(e.Model)):
		return apiChat
	}
	return apiConverse
}

// OpenAI's own reasoning models, which gpt-oss is not.
var openAIReasoning = regexp.MustCompile(`^openai\.gpt-([5-9]|[1-9][0-9])`)

// noSampling tells whether a model takes no temperature but its own.
func noSampling(base string) bool {
	return openAIReasoning.MatchString(base) || strings.HasPrefix(base, "xai.")
}

// bedrockChat sets what a chat completion of this model is sent when the
// settings are silent.
func bedrockChat(q LLMRequest, body map[string]any) error {
	base := bedrockModel(q.Endpoint.Model)
	ossModel := strings.HasPrefix(base, "openai.gpt-oss")
	switch {
	case q.Endpoint.ReasoningEffort == "" && ossModel:
		// It cannot stop thinking.
		body["reasoning_effort"] = "low"
	case q.Endpoint.ReasoningEffort == "" && openAIReasoning.MatchString(base):
		body["reasoning_effort"] = "none"
	case q.Endpoint.ReasoningEffort == "none" && ossModel:
		delete(body, "reasoning_effort")
	}
	if q.Endpoint.Temperature == nil && !noSampling(base) {
		body["temperature"] = 0
	}
	return nil
}

// bedrockSigV4 signs with the endpoint's AWS identity.
func bedrockSigV4(e LLMEndpoint, client *http.Client) (llmauth.Authorizer, error) {
	region := e.awsRegion()
	if region == "" {
		return nil, errNoRegion
	}
	if err := checkAWSAddress(e.baseURL()); err != nil {
		return nil, err
	}
	return llmauth.NewSigV4(llmauth.AWS{
		Region: region, Profile: e.AWS.Profile,
		AccessKeyID: e.AWS.AccessKeyID, SecretAccessKey: e.AWS.SecretAccessKey, SessionToken: e.AWS.SessionToken,
		RoleARN: e.AWS.RoleARN, ExternalID: e.AWS.ExternalID,
	}, awsCredentialClient(client)), nil
}

var errNoRegion = errors.New("set AWS.Region, or AWS_REGION, or a region in the AWS profile")

// bedrockAuth is how bedrock signs in without APIKey or APIKeyFile. Auth: apikey
// takes the key in the environment. With Auth unset, AWS settings win over that
// key, which wins over the default chain, as in AWS's own tools.
func bedrockAuth(e LLMEndpoint, client *http.Client) (llmauth.Authorizer, error) {
	if e.Auth == "apikey" || e.AWS.AccessKeyID == "" && e.AWS.Profile == "" && e.AWS.RoleARN == "" {
		if key := os.Getenv(bedrockKeyVariable); key != "" {
			if err := checkAWSAddress(e.baseURL()); err != nil {
				return nil, err
			}
			return llmauth.New(llmauth.Bearer, llmauth.Key(key)), nil
		}
	}
	return bedrockSigV4(e, client)
}

// checkAWS reports AWS settings that do not go together. It repeats no value.
func (e LLMEndpoint) checkAWS() []error {
	var problems []error
	add := func(text string) { problems = append(problems, errors.New(text)) }
	if e.Provider != "bedrock" {
		if e.AWS != (LLMAWS{}) {
			add("AWS is for Provider: bedrock")
		}
		if e.API == apiConverse {
			add("API: converse is for Provider: bedrock")
		}
		return problems
	}
	a := e.AWS
	if (a.AccessKeyID == "") != (a.SecretAccessKey == "") {
		add("set both AWS.AccessKeyID and AWS.SecretAccessKey, or neither")
	}
	if a.SessionToken != "" && a.AccessKeyID == "" {
		add("AWS.SessionToken goes with AWS.AccessKeyID")
	}
	if a.ExternalID != "" && a.RoleARN == "" {
		add("AWS.ExternalID goes with AWS.RoleARN")
	}
	if (e.APIKey != "" || e.APIKeyFile != "") && (a.AccessKeyID != "" || a.RoleARN != "" || a.Profile != "") {
		add("set a Bedrock API key or AWS credentials, not both")
	}
	if e.Model != "" && e.awsRegion() == "" && (e.URL == "" || e.Auth == "sigv4") {
		problems = append(problems, errNoRegion)
	}
	// Without a key of its own, what is sent is this machine's.
	identity := e.Auth == "sigv4" || e.Auth != "none" && e.APIKey == "" && e.APIKeyFile == ""
	if base := e.baseURL(); identity && base != "" {
		if err := checkAWSAddress(base); err != nil {
			problems = append(problems, err)
		}
	}
	return problems
}

// The addresses AWS gives credentials to a machine or container at: the
// instance metadata service, ECS task roles and EKS Pod Identity.
var awsMetadataAddresses = []netip.Addr{
	netip.MustParseAddr("169.254.169.254"), netip.MustParseAddr("169.254.170.2"), netip.MustParseAddr("169.254.170.23"),
	netip.MustParseAddr("fd00:ec2::254"), netip.MustParseAddr("fd00:ec2::23"),
}

func isAWSMetadata(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && slices.Contains(awsMetadataAddresses, ip.Unmap())
}

// awsCredentialClient is client, except that it reaches AWS's metadata
// addresses directly: they are fixed, on this machine's own link, and
// BlockPrivateAddresses or a proxy would otherwise stop an instance's role.
func awsCredentialClient(client *http.Client) *http.Client {
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		return client
	}
	transport = transport.Clone()
	guarded, proxy := transport.DialContext, transport.Proxy
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if host, _, err := net.SplitHostPort(address); err == nil && isAWSMetadata(host) {
			dialer := net.Dialer{Timeout: DialTimeout}
			return dialer.DialContext(ctx, network, address)
		}
		return guarded(ctx, network, address)
	}
	if proxy != nil {
		transport.Proxy = func(req *http.Request) (*url.URL, error) {
			if isAWSMetadata(req.URL.Hostname()) {
				return nil, nil
			}
			return proxy(req)
		}
	}
	// The SDK fetches without the caller's deadline, so that callers can share.
	return &http.Client{Transport: transport, CheckRedirect: client.CheckRedirect, Timeout: 30 * time.Second}
}

// claudeName matches the names from Claude 4 on.
var claudeName = regexp.MustCompile(`^anthropic\.claude-([a-z]+)-([0-9]+)(?:-([0-9]{1,2}))?(?:$|-|:)`)

// claudeVersion reads anthropic.claude-sonnet-4-6 as sonnet, 406. The older
// claude-3 names count as 300.
func claudeVersion(base string) (family string, version int) {
	m := claudeName.FindStringSubmatch(base)
	if m == nil {
		return "", 300
	}
	major, _ := strconv.Atoi(m[2])
	minor, _ := strconv.Atoi(m[3])
	return m[1], major*100 + minor
}
