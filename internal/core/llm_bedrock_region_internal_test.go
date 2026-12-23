package core

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// hideAWSSettings hides this machine's AWS settings and writes shared as the
// config file, whose path it returns.
func hideAWSSettings(t *testing.T, shared string) string {
	t.Helper()
	for _, entry := range os.Environ() {
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "AWS_") {
			t.Setenv(name, "")
			_ = os.Unsetenv(name)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte(shared), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CONFIG_FILE", path)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "none"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	return path
}

func cachedProfileRegions(path string) (n int) {
	profileRegions.Range(func(key, _ any) bool {
		if strings.HasSuffix(key.(string), path) {
			n++
		}
		return true
	})
	return n
}

// The profile is only read for a Region that is not known otherwise.
func TestAWSRegionReadsProfileLast(t *testing.T) {
	path := hideAWSSettings(t, "[default]\nregion = ap-south-1\n")
	for _, e := range []LLMEndpoint{
		{AWS: LLMAWS{Region: "eu-west-1"}},
		{Model: "arn:aws:bedrock:eu-west-1:111122223333:inference-profile/a"},
	} {
		if got := e.awsRegion(); got != "eu-west-1" || cachedProfileRegions(path) != 0 {
			t.Errorf("%q, profile read %d times", got, cachedProfileRegions(path))
		}
	}
	t.Setenv("AWS_DEFAULT_REGION", "eu-west-2")
	if got := (LLMEndpoint{}).awsRegion(); got != "eu-west-2" || cachedProfileRegions(path) != 0 {
		t.Errorf("%q, profile read %d times", got, cachedProfileRegions(path))
	}
}

// Reading a profile's Region asks nothing of the network, which loading the
// SDK's whole config does for a container's credentials address.
func TestProfileRegionReadsFilesOnly(t *testing.T) {
	hideAWSSettings(t, "[default]\nregion = ap-south-1\n")
	t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", "http://made-up.invalid/credentials")
	if got := (LLMEndpoint{}).awsRegion(); got != "ap-south-1" {
		t.Errorf("%q", got)
	}
}

// A profile that gives no Region is not read again at once, and is later.
func TestProfileRegionFailureIsKeptBriefly(t *testing.T) {
	for name, broken := range map[string]string{"no profile": "", "no region": "[profile made-up]\n"} {
		t.Run(name, func(t *testing.T) {
			path := hideAWSSettings(t, broken)
			old := profileRegionNow
			t.Cleanup(func() { profileRegionNow = old })
			at := time.Now()
			profileRegionNow = func() time.Time { return at }
			e := LLMEndpoint{AWS: LLMAWS{Profile: "made-up"}}
			if got := e.awsRegion(); got != "" {
				t.Fatalf("%q", got)
			}
			if err := os.WriteFile(path, []byte("[profile made-up]\nregion = ca-central-1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := e.awsRegion(); got != "" {
				t.Errorf("read again at once: %q", got)
			}
			at = at.Add(2 * time.Minute)
			if got := e.awsRegion(); got != "ca-central-1" {
				t.Errorf("not read again: %q", got)
			}
		})
	}
}

// The mantle endpoint is signed for its own service.
func TestBedrockSigningService(t *testing.T) {
	hideAWSSettings(t, "")
	for url, want := range map[string]string{
		"": "/bedrock/",
		"https://bedrock-mantle.us-east-1.api.aws/openai/v1":            "/bedrock-mantle/",
		"https://BEDROCK-MANTLE.us-east-1.api.aws/v1":                   "/bedrock-mantle/",
		"https://vpce-0a1.bedrock-mantle.us-east-1.vpce.amazonaws.com":  "/bedrock-mantle/",
		"https://vpce-0a1.bedrock-runtime.us-east-1.vpce.amazonaws.com": "/bedrock/",
	} {
		e := LLMEndpoint{Provider: "bedrock", URL: url, Model: "made-up", AWS: LLMAWS{
			Region: "us-east-1", AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "made-up",
		}}
		auth, err := bedrockSigV4(e, newLLMClient(true))
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, e.baseURL(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := auth.Authorize(context.Background(), req, nil); err != nil {
			t.Fatal(err)
		}
		if got := req.Header.Get("Authorization"); !strings.Contains(got, want+"aws4_request") {
			t.Errorf("%s: %s", url, got)
		}
	}
}

// Sovereign and isolated Regions have other addresses, which are not made up.
func TestBedrockUnsupportedRegions(t *testing.T) {
	hideAWSSettings(t, "")
	for _, region := range []string{"eusc-de-east-1", "us-iso-east-1", "us-isob-east-1", "us-isof-south-1", "eu-isoe-west-1"} {
		for _, auth := range []string{"", "sigv4"} {
			e := LLMEndpoint{Provider: "bedrock", Model: "made-up", UserPrompt: "x", Auth: auth, AWS: LLMAWS{Region: region}}
			if got := bedrockURL(e); got != "" {
				t.Errorf("%s: address %s", region, got)
			}
			if _, err := bedrockSigV4(e, newLLMClient(true)); !errors.Is(err, errUnsupportedRegion) {
				t.Errorf("%s: %v", region, err)
			}
			for _, err := range []error{TestLLMEndpoint(context.Background(), e), errorsOf(e)} {
				if err == nil || !strings.Contains(err.Error(), errUnsupportedRegion.Error()) || strings.Contains(err.Error(), errNoRegion.Error()) {
					t.Errorf("%s: %v", region, err)
				}
			}
		}
		// An address and key of the user's own need no Region.
		e := LLMEndpoint{Provider: "bedrock", Model: "made-up", URL: "https://made-up.example/v1", APIKey: "made-up", AWS: LLMAWS{Region: region}}
		if err := errorsOf(e); err != nil {
			t.Errorf("%s with URL and APIKey: %v", region, err)
		}
	}
}

func errorsOf(e LLMEndpoint) error { return errors.Join(e.checkAWS()...) }
