package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

// useShutdownContext replaces the shutdown context for one test and returns
// the function that "stops the program".
func useShutdownContext(t *testing.T) context.CancelFunc {
	t.Helper()
	old := shutdownContext
	ctx, cancel := context.WithCancel(context.Background())
	shutdownContext = ctx
	t.Cleanup(func() { shutdownContext = old; cancel() })
	return cancel
}

// Every outside call stops when the program is asked to stop.
func TestShutdownCancelsCallsInFlight(t *testing.T) {
	calls := map[string]func(url string) error{
		"webhook": func(url string) error {
			return WebHookReceiver{URL: url, Method: "POST", PayloadGoTemplate: "x"}.Send(receivedMessage())
		},
		"discord": func(url string) error { return DiscordReceiver{URL: url}.Send(receivedMessage()) },
		"mastodon": func(url string) error {
			return MastodonReceiver{Server: url, PostGoTemplate: "x"}.Send(receivedMessage())
		},
		"tar1090": func(url string) error {
			_, err := Tar1090Annotator{URL: url}.Annotate(receivedMessage())
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			stop := useShutdownContext(t)
			f := newFakeServer(t)
			release := make(chan struct{})
			f.respond = func(http.ResponseWriter, *http.Request) { <-release }
			defer close(release)
			done := make(chan error, 1)
			go func() { done <- call(f.URL) }()
			<-f.requests
			stop()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("error = %v, want context.Canceled", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the call did not stop")
			}
		})
	}
}

func TestHTTPClientHasATimeout(t *testing.T) {
	if httpClient.Timeout <= 0 {
		t.Error("no timeout")
	}
}

func TestOversizedReplyIsAnError(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(strings.Repeat("x", 100))) }
	req, err := newRequest(http.MethodGet, f.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := doRequest(req, 10); err == nil {
		t.Error("no error")
	}
}

func TestShutdownSignal(t *testing.T) {
	signals := make(chan os.Signal, 1)
	exited := make(chan int, 1)
	ctx := watchShutdown(signals, time.Millisecond, func(code int) { exited <- code })
	if ctx.Err() != nil {
		t.Fatal("cancelled before any signal")
	}
	signals <- syscall.SIGTERM
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the signal did not cancel the context")
	}
	// The program must still exit even if nothing else is listening yet.
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("no exit")
	}
}
