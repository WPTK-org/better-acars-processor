package llmauth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/smithy-go/logging"
)

// hideAWS hides this machine's AWS settings and writes shared as the config
// file, whose path it returns.
func hideAWS(t *testing.T, shared string) string {
	t.Helper()
	for _, entry := range os.Environ() {
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "AWS_") {
			t.Setenv(name, "")
			_ = os.Unsetenv(name)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	writeFile(t, path, shared)
	t.Setenv("AWS_CONFIG_FILE", path)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "none"))
	return path
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func authorize(t *testing.T, s *SigV4) (string, error) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "https://bedrock-runtime.us-east-1.amazonaws.com/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Authorize(context.Background(), req, nil)
	return req.Header.Get("Authorization"), err
}

// Credentials that cannot be had are loaded anew for the next request, so a
// profile that is put right is used.
func TestSigV4ReloadsAfterFailure(t *testing.T) {
	path := hideAWS(t, "[default]\ncredential_process = exit 1\n")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	signer := NewSigV4(AWS{Region: "us-east-1"}, http.DefaultClient)
	if _, err := authorize(t, signer); err == nil {
		t.Fatal("signed")
	}
	writeFile(t, path, "[default]\naws_access_key_id = AKIDEXAMPLE\naws_secret_access_key = made-up\n")
	if got, err := authorize(t, signer); err != nil || !strings.Contains(got, "Credential=AKIDEXAMPLE/") {
		t.Errorf("%q, %v", got, err)
	}
}

// The machine's role is not used in place of a profile that was chosen, unless
// the profile asks for it.
func TestSigV4InstanceMetadata(t *testing.T) {
	var asked atomic.Int32
	metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(metadata.Close)
	const shared = `[profile empty]
region = us-east-1
[profile machine]
role_arn = arn:aws:iam::111122223333:role/made-up
credential_source = Ec2InstanceMetadata
[profile chained]
role_arn = arn:aws:iam::111122223333:role/other
source_profile = machine
`
	for name, tc := range map[string]struct {
		profile, variable string
		want              bool
	}{
		"a profile that is not there": {"mistyped", "", false},
		"nothing configured":          {"", "", true},
		"a profile without":           {"empty", "", false},
		"AWS_PROFILE without":         {"", "empty", false},
		"a profile that asks":         {"machine", "", true},
		"a source that asks":          {"chained", "", true},
		"AWS_PROFILE that asks":       {"", "machine", true},
		"the setting wins the env":    {"empty", "machine", false},
	} {
		t.Run(name, func(t *testing.T) {
			hideAWS(t, shared)
			t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", metadata.URL)
			if tc.variable != "" {
				t.Setenv("AWS_PROFILE", tc.variable)
			}
			asked.Store(0)
			signer := NewSigV4(AWS{Region: "us-east-1", Profile: tc.profile}, http.DefaultClient)
			if _, err := authorize(t, signer); err == nil {
				t.Fatal("signed")
			}
			if got := asked.Load() > 0; got != tc.want {
				t.Errorf("metadata asked: %v", got)
			}
		})
	}
}

// A mistyped AWS_DEFAULT_PROFILE is not answered with the machine's role.
func TestSigV4MistypedDefaultProfile(t *testing.T) {
	hideAWS(t, "")
	t.Setenv("AWS_DEFAULT_PROFILE", "mistyped")
	if !NewSigV4(AWS{Region: "us-east-1"}, http.DefaultClient).otherProfile(context.Background()) {
		t.Error("the machine's role may be used")
	}
}

// lateProvider fails when released, after its caller has given up.
type lateProvider struct{ release chan struct{} }

func (p lateProvider) Retrieve(context.Context) (aws.Credentials, error) {
	<-p.release
	return aws.Credentials{}, errors.New("made up")
}

// A fetch that ends in error after the request gave up, such as a hung
// credential_process, must not be kept until a restart.
func TestSigV4DropsAfterALateFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		signer := NewSigV4(AWS{Region: "us-east-1"}, http.DefaultClient)
		signer.creds = &loaded{lateProvider{release}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		req, err := http.NewRequest(http.MethodPost, "https://bedrock-runtime.us-east-1.amazonaws.com/x", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := signer.Authorize(ctx, req, nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if signer.creds == nil {
			t.Fatal("dropped while the fetch may still succeed")
		}
		close(release)
		synctest.Wait()
		if signer.creds != nil {
			t.Error("kept after the fetch failed")
		}
	})
}

// The SDK's own log, which can name accounts and roles, goes nowhere.
func TestSigV4SDKDoesNotLog(t *testing.T) {
	hideAWS(t, "")
	var options config.LoadOptions
	for _, set := range NewSigV4(AWS{Region: "us-east-1"}, http.DefaultClient).loadOptions(context.Background()) {
		if err := set(&options); err != nil {
			t.Fatal(err)
		}
	}
	if _, quiet := options.Logger.(logging.Nop); !quiet {
		t.Errorf("logger %T", options.Logger)
	}
}

// The service named in the signature is the one asked for.
func TestSigV4Service(t *testing.T) {
	hideAWS(t, "")
	for service, want := range map[string]string{"": "/bedrock/", "bedrock-mantle": "/bedrock-mantle/"} {
		signer := NewSigV4(AWS{Region: "us-east-1", Service: service, AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "made-up"}, http.DefaultClient)
		if got, err := authorize(t, signer); err != nil || !strings.Contains(got, want+"aws4_request") {
			t.Errorf("%q: %q, %v", service, got, err)
		}
	}
}
