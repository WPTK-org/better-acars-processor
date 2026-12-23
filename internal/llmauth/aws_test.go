package llmauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

// What SigV4 sends is what the SDK's signer gives for the same request and
// time.
func TestSigV4MatchesTheSDK(t *testing.T) {
	none := filepath.Join(t.TempDir(), "none")
	t.Setenv("AWS_CONFIG_FILE", none)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", none)
	for _, name := range []string{"AWS_PROFILE", "AWS_CA_BUNDLE"} {
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	body := []byte(`{"messages":[]}`)
	request := func() *http.Request {
		req, err := http.NewRequest(http.MethodPost,
			"https://bedrock-runtime.us-east-1.amazonaws.com/model/a%3Ab%2Fc/converse", strings.NewReader(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		return req
	}
	signer := NewSigV4(AWS{Region: "us-east-1", AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "made-up"}, http.DefaultClient)
	signer.Now = func() time.Time { return at }
	got := request()
	if err := signer.Authorize(context.Background(), got, body); err != nil {
		t.Fatal(err)
	}
	want := request()
	sum := sha256.Sum256(body)
	err := v4.NewSigner().SignHTTP(context.Background(), aws.Credentials{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "made-up"},
		want, hex.EncodeToString(sum[:]), "bedrock", "us-east-1", at)
	if err != nil {
		t.Fatal(err)
	}
	for _, header := range []string{"Authorization", "X-Amz-Date"} {
		if got.Header.Get(header) != want.Header.Get(header) || got.Header.Get(header) == "" {
			t.Errorf("%s: %q, want %q", header, got.Header.Get(header), want.Header.Get(header))
		}
	}

	// A small difference of clocks is left alone, a large one corrected.
	for _, tc := range []struct {
		date string
		want string
	}{
		{at.Add(time.Minute).Format(http.TimeFormat), "20260102T030405Z"},
		{at.Add(time.Hour).Format(http.TimeFormat), "20260102T040405Z"},
		{"not a date", "20260102T040405Z"},
		{at.Format(http.TimeFormat), "20260102T030405Z"},
	} {
		signer.ReadDate(tc.date)
		req := request()
		if err := signer.Authorize(context.Background(), req, body); err != nil {
			t.Fatal(err)
		}
		if req.Header.Get("X-Amz-Date") != tc.want {
			t.Errorf("%s: signed at %s", tc.date, req.Header.Get("X-Amz-Date"))
		}
	}
	signer.Invalidate(nil)
}
