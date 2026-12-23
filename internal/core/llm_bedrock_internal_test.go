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
