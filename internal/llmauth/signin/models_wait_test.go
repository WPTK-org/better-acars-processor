package signin_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// A caller that gives up on the list does not return before the renewal it set
// off is on disk.
func TestModelsWaitsForARenewal(t *testing.T) {
	testutil.Bubble(t, modelsWaitsForARenewal)
}

func modelsWaitsForARenewal(t *testing.T) {
	f := newBubbleFake(t)
	path := filepath.Join(t.TempDir(), "signin.json")
	signInChatGPT(t, f, f.manager(path))
	m := f.manager(path)
	base := f.Client().Transport
	m.HTTP = &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "refresh_token") {
			time.Sleep(10 * time.Second)
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		return base.RoundTrip(r)
	})}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := m.Models(ctx); err == nil {
		t.Error("no error for a caller that gave up")
	}
	if !strings.Contains(stored(t, path), "refresh-1") {
		t.Error("the renewed token was not on disk when Models returned")
	}
}
