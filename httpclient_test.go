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

	"github.com/newrelic/newrelic-telemetry-sdk-go/telemetry"
	log "github.com/sirupsen/logrus"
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

// A reply outside 2xx is an error for every receiver and lookup.
func TestErrorStatusIsAnError(t *testing.T) {
	calls := map[string]func(t *testing.T, url string) error{
		"webhook": func(_ *testing.T, url string) error {
			return WebHookReceiver{URL: url, Method: "POST", PayloadGoTemplate: "x"}.Send(receivedMessage())
		},
		"discord": func(_ *testing.T, url string) error { return DiscordReceiver{URL: url}.Send(receivedMessage()) },
		"tar1090": func(_ *testing.T, url string) error {
			_, err := Tar1090Annotator{URL: url}.Annotate(receivedMessage())
			return err
		},
		"adsb": func(t *testing.T, url string) error {
			old := adsbapiv2
			adsbapiv2 = url + "/v2/%s"
			t.Cleanup(func() { adsbapiv2 = old })
			_, err := ADSBExchangeAnnotator{APIKey: "made-up"}.Annotate(receivedMessage())
			return err
		},
		"new relic": func(t *testing.T, url string) error {
			useNewRelicAt(t, url)
			return NewRelicReceiver{APIKey: "made-up"}.Send(receivedMessage())
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			f := newFakeServer(t)
			f.respond = func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte("{}"))
			}
			err := call(t, f.URL)
			if err == nil || !strings.Contains(err.Error(), "403") {
				t.Errorf("error = %v, want one naming the 403", err)
			}
		})
	}
}

func TestNewRelicSends(t *testing.T) {
	f := newFakeServer(t)
	useNewRelicAt(t, f.URL)
	for range 2 {
		if err := (NewRelicReceiver{APIKey: "made-up"}).Send(receivedMessage()); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.all()); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
}

// A redirect that would turn a POST into a GET loses the message.
func TestRedirectedPostIsAnError(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}
	err := WebHookReceiver{URL: f.URL, Method: "POST", PayloadGoTemplate: "x"}.Send(receivedMessage())
	if err == nil || !strings.Contains(err.Error(), "302") {
		t.Errorf("error = %v, want one naming the 302", err)
	}
}

// useNewRelicAt sends New Relic events to a fake server.
func useNewRelicAt(t *testing.T, url string) {
	t.Helper()
	old := newRelicOptions
	reset := func() { harvester, configured = nil, false }
	reset()
	newRelicOptions = []func(*telemetry.Config){telemetry.ConfigEventsURLOverride(url + "/events")}
	t.Cleanup(func() { newRelicOptions = old; reset() })
}

const (
	madeUpPath  = "/api/webhooks/1234/made-up-secret"
	madeUpQuery = "token=other-secret"
)

// No error or log line may carry a URL's path or query.
func TestURLPathAndQueryStayOut(t *testing.T) {
	closed := downURL(t)
	echo := newFakeServer(t)
	echo.respond = func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RawQuery, "redirect") {
			w.Header().Set("Location", "http://[bad"+madeUpPath)
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		if strings.Contains(r.URL.RawQuery, "refuse") {
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = w.Write([]byte("no route " + r.URL.String()))
	}
	suffix := madeUpPath + "?" + madeUpQuery
	targets := map[string]string{
		"server down":  closed + suffix,
		"refused":      echo.URL + suffix + "&refuse=1",
		"accepted":     echo.URL + suffix,
		"bad redirect": echo.URL + suffix + "&redirect=1",
		"no scheme":    "example.invalid" + suffix,
		"unparseable":  "http://exa mple.invalid" + suffix,
		"control char": "http://example.invalid" + suffix + "\x7f",
		"other scheme": "htps://example.invalid" + suffix,
	}
	receivers := map[string]func(url string) Receiver{
		"webhook": func(url string) Receiver {
			return WebHookReceiver{URL: url, Method: "POST", PayloadGoTemplate: "x"}
		},
		"discord": func(url string) Receiver { return DiscordReceiver{URL: url} },
		"mastodon": func(url string) Receiver {
			return MastodonReceiver{Server: url, PostGoTemplate: "x"}
		},
	}
	logs := captureLogs(t)
	for receiver, build := range receivers {
		for name, target := range targets {
			logs.Reset()
			err := build(target).Send(receivedMessage())
			text := logs.String()
			if err != nil {
				text += err.Error()
			}
			for _, secret := range []string{"made-up-secret", "other-secret"} {
				if strings.Contains(text, secret) {
					t.Errorf("%s, %s: %q shown: %s", receiver, name, secret, text)
				}
			}
		}
	}
	for name, target := range targets {
		_, err := Tar1090Annotator{URL: target}.Annotate(receivedMessage())
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("tar1090, %s: %s", name, err)
		}
	}
}

func captureLogs(t *testing.T) *strings.Builder {
	t.Helper()
	b := &strings.Builder{}
	out, level := log.StandardLogger().Out, log.GetLevel()
	log.SetOutput(b)
	log.SetLevel(log.DebugLevel)
	t.Cleanup(func() { log.SetOutput(out); log.SetLevel(level) })
	return b
}
