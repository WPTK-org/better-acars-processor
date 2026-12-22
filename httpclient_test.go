package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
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
			return send(WebHookReceiver{URL: url, Method: "POST", PayloadGoTemplate: "x"}, newStore(), receivedMessage())
		},
		"discord": func(url string) error { return send(DiscordReceiver{URL: url}, newStore(), receivedMessage()) },
		"mastodon": func(url string) error {
			return send(MastodonReceiver{Server: url, PostGoTemplate: "x"}, newStore(), receivedMessage())
		},
		"tar1090": func(url string) error {
			_, err := Tar1090Annotator{URL: url}.Annotate(newStore(), receivedMessage())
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

// A reply outside 2xx is an error for every receiver and lookup.
func TestErrorStatusIsAnError(t *testing.T) {
	calls := map[string]func(t *testing.T, url string) error{
		"webhook": func(_ *testing.T, url string) error {
			return send(WebHookReceiver{URL: url, Method: "POST", PayloadGoTemplate: "x"}, newStore(), receivedMessage())
		},
		"discord": func(_ *testing.T, url string) error {
			return send(DiscordReceiver{URL: url}, newStore(), receivedMessage())
		},
		"tar1090": func(_ *testing.T, url string) error {
			_, err := Tar1090Annotator{URL: url}.Annotate(newStore(), receivedMessage())
			return err
		},
		"adsb": func(t *testing.T, url string) error {
			old := adsbapiv2
			adsbapiv2 = url + "/v2/%s"
			t.Cleanup(func() { adsbapiv2 = old })
			_, err := ADSBExchangeAnnotator{APIKey: "made-up"}.Annotate(newStore(), receivedMessage())
			return err
		},
		"new relic": func(t *testing.T, url string) error {
			useNewRelicAt(t, url)
			return send(NewRelicReceiver{APIKey: "made-up"}, newStore(), receivedMessage())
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
		if err := send(NewRelicReceiver{APIKey: "made-up"}, newStore(), receivedMessage()); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.all()); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// An unreachable New Relic fails as a dial error, which is retried, so the
// request must have longer than the dial does.
func TestNewRelicOutlastsDialing(t *testing.T) {
	f := newFakeServer(t)
	useNewRelicAt(t, f.URL)
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	var left time.Duration
	http.DefaultTransport = transportFunc(func(r *http.Request) (*http.Response, error) {
		deadline, _ := r.Context().Deadline()
		left = time.Until(deadline)
		return old.RoundTrip(r)
	})
	if err := send(NewRelicReceiver{APIKey: "made-up"}, newStore(), receivedMessage()); err != nil {
		t.Fatal(err)
	}
	if left <= dialTimeout {
		t.Errorf("the request had %s, want more than %s", left, dialTimeout)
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
	err := send(WebHookReceiver{URL: f.URL, Method: "POST", PayloadGoTemplate: "x"}, newStore(), receivedMessage())
	if err == nil || !strings.Contains(err.Error(), "302") {
		t.Errorf("error = %v, want one naming the 302", err)
	}
}

// useNewRelicAt sends New Relic events to a fake server.
func useNewRelicAt(t *testing.T, url string) {
	t.Helper()
	old := newRelicOptions
	newRelicOptions = []func(*telemetry.Config){telemetry.ConfigEventsURLOverride(url + "/events")}
	t.Cleanup(func() { newRelicOptions = old })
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
			err := send(build(target), newStore(), receivedMessage())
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
		_, err := Tar1090Annotator{URL: target}.Annotate(newStore(), receivedMessage())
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

// A redirect may not send a request, and its headers, to another host, and no
// followed redirect tells where it came from.
func TestRedirects(t *testing.T) {
	other := newFakeServer(t)
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, other.URL+"/landed", http.StatusTemporaryRedirect)
		case "/here":
			http.Redirect(w, r, "/landed", http.StatusTemporaryRedirect)
		}
	}
	get := func(path string) error {
		req, err := newRequest("GET", f.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = doRequest(req, replyLimit)
		return err
	}
	if err := get("/away"); err == nil || !strings.Contains(err.Error(), "307") {
		t.Errorf("to another host: error = %v, want one naming the 307", err)
	}
	if n := len(other.all()); n != 0 {
		t.Errorf("the other host got %d requests", n)
	}
	if err := get("/here"); err != nil {
		t.Fatal(err)
	}
	seen := f.all()
	if last := seen[len(seen)-1]; last.Path != "/landed" || last.Header.Get("Referer") != "" {
		t.Errorf("followed to %s with Referer %q", last.Path, last.Header.Get("Referer"))
	}
}

func TestWhichRedirectsAreFollowed(t *testing.T) {
	for _, c := range []struct {
		from, to string
		followed bool
	}{
		{"https://example.invalid/a", "https://example.invalid/b", true},
		{"http://example.invalid/a", "https://example.invalid/b", true},
		{"https://example.invalid/a", "http://example.invalid/b", false},
	} {
		from, err := newRequest("GET", c.from, nil)
		if err != nil {
			t.Fatal(err)
		}
		to, err := newRequest("GET", c.to, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := httpClient.CheckRedirect(to, []*http.Request{from}); (err == nil) != c.followed {
			t.Errorf("%s to %s: %v", c.from, c.to, err)
		}
	}
}
