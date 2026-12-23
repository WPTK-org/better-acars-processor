package core

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

// AWS's metadata addresses are reached directly, BlockPrivateAddresses and the
// proxy notwithstanding, and no other address is.
func TestAWSCredentialClient(t *testing.T) {
	old := currentDialRules()
	t.Cleanup(func() { rules.Store(&old) })
	SetDialRules(ACARSProcessorSettings{BlockPrivateAddresses: true})
	client := awsCredentialClient(newLLMClient(true))
	transport := client.Transport.(*http.Transport)
	for _, host := range []string{"169.254.169.254", "169.254.170.2", "169.254.170.23", "[fd00:ec2::254]"} {
		req, err := http.NewRequest(http.MethodGet, "http://"+host+"/x", nil)
		if err != nil {
			t.Fatal(err)
		}
		if proxy, err := transport.Proxy(req); proxy != nil || err != nil {
			t.Errorf("%s: proxy %v, %v", host, proxy, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		conn, err := transport.DialContext(ctx, "tcp", host+":80")
		cancel()
		if conn != nil {
			_ = conn.Close()
		}
		if errors.Is(err, ErrBlockedAddress) {
			t.Errorf("%s: %v", host, err)
		}
	}
	for _, address := range []string{"127.0.0.1:1", "169.254.1.1:80", "10.0.0.1:80"} {
		if _, err := transport.DialContext(context.Background(), "tcp", address); !errors.Is(err, ErrBlockedAddress) {
			t.Errorf("%s: %v", address, err)
		}
	}
}

// This machine's AWS identity goes to Bedrock over https and nowhere else,
// whatever URL says.
func TestAWSAddress(t *testing.T) {
	for base, want := range map[string]bool{
		"https://bedrock-runtime.us-east-1.amazonaws.com/openai/v1":        true,
		"https://bedrock-runtime-fips.us-gov-west-1.amazonaws.com":         true,
		"https://bedrock-runtime.cn-north-1.amazonaws.com.cn":              true,
		"https://bedrock-mantle.us-east-1.api.aws/openai/v1":               true,
		"https://vpce-0a1-b2.bedrock-runtime.us-east-1.vpce.amazonaws.com": true,
		"http://bedrock-runtime.us-east-1.amazonaws.com":                   false,
		"https://bedrock-runtime.s3.amazonaws.com/x":                       false,
		"https://bedrock.s3.us-east-1.amazonaws.com":                       false,
		"https://bedrock-runtime.us-east-1.elb.amazonaws.com":              false,
		"https://bedrock-runtime.us-east-1.amazonaws.com.attacker.invalid": false,
		"https://bedrock-runtime.us-east-1.amazonaws.com@attacker.invalid": false,
		"https://user@bedrock-runtime.us-east-1.amazonaws.com":             false,
		"https://proxy.example.com/openai/v1":                              false,
		"http://127.0.0.1:11434/v1":                                        false,
		"https://localhost/openai/v1":                                      false,
		"https://bedrock-runtime.us-east-1.amazonaws.com.":                 false,
		"://": false,
	} {
		if got := checkAWSAddress(base) == nil; got != want {
			t.Errorf("%s: %v", base, got)
		}
	}
	for _, name := range []string{"AWS_REGION", "AWS_DEFAULT_REGION", "AWS_PROFILE"} {
		t.Setenv(name, "")
	}
	t.Setenv(bedrockKeyVariable, "made-up")
	const leftover = "http://127.0.0.1:11434/v1"
	client := newLLMClient(true)
	// The URL of the default settings, left in place.
	for _, auth := range []string{"", "sigv4", "apikey"} {
		e := LLMEndpoint{Provider: "bedrock", URL: leftover, Model: "made-up", Auth: auth, AWS: LLMAWS{Region: "us-east-1"}}
		if err := errors.Join(e.checkAWS()...); !errors.Is(err, errAWSAddress) {
			t.Errorf("%q: %v", auth, err)
		}
		signIn := bedrockAuth
		if auth == "sigv4" {
			signIn = bedrockSigV4
		}
		if a, err := signIn(e, client); a != nil || !errors.Is(err, errAWSAddress) {
			t.Errorf("%q: signed in, %v", auth, err)
		}
	}
	// A key set for that address is the user's to send.
	e := LLMEndpoint{Provider: "bedrock", URL: leftover, Model: "made-up", APIKey: "made-up", AWS: LLMAWS{Region: "us-east-1"}}
	if err := errors.Join(e.checkAWS()...); err != nil {
		t.Error(err)
	}
}

func TestBedrockHosts(t *testing.T) {
	for host, want := range map[string]bool{
		"bedrock-runtime.us-east-1.amazonaws.com":                  true,
		"bedrock-runtime.cn-north-1.amazonaws.com.cn":              true,
		"bedrock-mantle.us-east-1.api.aws":                         true,
		"vpce-0a1.bedrock-runtime.us-east-1.vpce.amazonaws.com":    true,
		"bedrock.example.com":                                      false,
		"s3.us-east-1.amazonaws.com":                               false,
		"bedrock-runtime.us-east-1.amazonaws.com.attacker.invalid": false,
	} {
		if got := bedrockHost(host); got != want {
			t.Errorf("%s: %v", host, got)
		}
	}
	if got := bedrockURL(LLMEndpoint{Model: "openai.gpt-oss-20b-1:0", AWS: LLMAWS{Region: "cn-north-1"}}); got != "https://bedrock-runtime.cn-north-1.amazonaws.com.cn/openai/v1" {
		t.Error(got)
	}
}
