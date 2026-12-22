package core_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Every outside call stops when the program is asked to stop.
func TestShutdownCancelsCallsInFlight(t *testing.T) {
	calls := map[string]func(url string) error{
		"webhook": func(url string) error {
			return testutil.Send(receivers.WebHookReceiver{URL: url, Method: "POST", PayloadGoTemplate: "x"}, core.NewStore(), testutil.ReceivedMessage())
		},
		"discord": func(url string) error {
			return testutil.Send(receivers.DiscordReceiver{URL: url}, core.NewStore(), testutil.ReceivedMessage())
		},
		"mastodon": func(url string) error {
			return testutil.Send(receivers.MastodonReceiver{Server: url, PostGoTemplate: "x"}, core.NewStore(), testutil.ReceivedMessage())
		},
		"tar1090": func(url string) error {
			_, err := annotators.Tar1090Annotator{URL: url}.Annotate(core.NewStore(), testutil.ReceivedMessage())
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			stop := testutil.UseShutdownContext(t)
			f := testutil.NewFakeServer(t)
			release := make(chan struct{})
			f.Respond = func(http.ResponseWriter, *http.Request) { <-release }
			defer close(release)
			done := make(chan error, 1)
			go func() { done <- call(f.URL) }()
			<-f.Requests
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
	if core.HTTPClient.Timeout <= 0 {
		t.Error("no timeout")
	}
}

func TestOversizedReplyIsAnError(t *testing.T) {
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(strings.Repeat("x", 100))) }
	req, err := core.NewRequest(http.MethodGet, f.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := core.DoRequest(req, 10); err == nil {
		t.Error("no error")
	}
}

// A reply outside 2xx is an error for every receiver and lookup.
func TestErrorStatusIsAnError(t *testing.T) {
	calls := map[string]func(t *testing.T, url string) error{
		"webhook": func(_ *testing.T, url string) error {
			return testutil.Send(receivers.WebHookReceiver{URL: url, Method: "POST", PayloadGoTemplate: "x"}, core.NewStore(), testutil.ReceivedMessage())
		},
		"discord": func(_ *testing.T, url string) error {
			return testutil.Send(receivers.DiscordReceiver{URL: url}, core.NewStore(), testutil.ReceivedMessage())
		},
		"tar1090": func(_ *testing.T, url string) error {
			_, err := annotators.Tar1090Annotator{URL: url}.Annotate(core.NewStore(), testutil.ReceivedMessage())
			return err
		},
		"adsb": func(t *testing.T, url string) error {
			old := annotators.Adsbapiv2
			annotators.Adsbapiv2 = url + "/v2/%s"
			t.Cleanup(func() { annotators.Adsbapiv2 = old })
			_, err := annotators.ADSBExchangeAnnotator{APIKey: "made-up"}.Annotate(core.NewStore(), testutil.ReceivedMessage())
			return err
		},
		"new relic": func(t *testing.T, url string) error {
			testutil.UseNewRelicAt(t, url)
			return testutil.Send(receivers.NewRelicReceiver{APIKey: "made-up"}, core.NewStore(), testutil.ReceivedMessage())
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			f := testutil.NewFakeServer(t)
			f.Respond = func(w http.ResponseWriter, _ *http.Request) {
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
	f := testutil.NewFakeServer(t)
	testutil.UseNewRelicAt(t, f.URL)
	for range 2 {
		if err := testutil.Send(receivers.NewRelicReceiver{APIKey: "made-up"}, core.NewStore(), testutil.ReceivedMessage()); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.All()); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// An unreachable New Relic fails as a dial error, which is retried, so the
// request must have longer than the dial does.
func TestNewRelicOutlastsDialing(t *testing.T) {
	f := testutil.NewFakeServer(t)
	testutil.UseNewRelicAt(t, f.URL)
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	var left time.Duration
	http.DefaultTransport = transportFunc(func(r *http.Request) (*http.Response, error) {
		deadline, _ := r.Context().Deadline()
		left = time.Until(deadline)
		return old.RoundTrip(r)
	})
	if err := testutil.Send(receivers.NewRelicReceiver{APIKey: "made-up"}, core.NewStore(), testutil.ReceivedMessage()); err != nil {
		t.Fatal(err)
	}
	if left <= core.DialTimeout {
		t.Errorf("the request had %s, want more than %s", left, core.DialTimeout)
	}
}

// A redirect that would turn a POST into a GET loses the message.
func TestRedirectedPostIsAnError(t *testing.T) {
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}
	err := testutil.Send(receivers.WebHookReceiver{URL: f.URL, Method: "POST", PayloadGoTemplate: "x"}, core.NewStore(), testutil.ReceivedMessage())
	if err == nil || !strings.Contains(err.Error(), "302") {
		t.Errorf("error = %v, want one naming the 302", err)
	}
}

const (
	madeUpPath  = "/api/webhooks/1234/made-up-secret"
	madeUpQuery = "token=other-secret"
)

// No error or log line may carry a URL's path or query.
func TestURLPathAndQueryStayOut(t *testing.T) {
	closed := testutil.DownURL(t)
	echo := testutil.NewFakeServer(t)
	echo.Respond = func(w http.ResponseWriter, r *http.Request) {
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
	receivers := map[string]func(url string) core.Receiver{
		"webhook": func(url string) core.Receiver {
			return receivers.WebHookReceiver{URL: url, Method: "POST", PayloadGoTemplate: "x"}
		},
		"discord": func(url string) core.Receiver { return receivers.DiscordReceiver{URL: url} },
		"mastodon": func(url string) core.Receiver {
			return receivers.MastodonReceiver{Server: url, PostGoTemplate: "x"}
		},
	}
	logs := testutil.CaptureLogs(t)
	for receiver, build := range receivers {
		for name, target := range targets {
			logs.Reset()
			err := testutil.Send(build(target), core.NewStore(), testutil.ReceivedMessage())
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
		_, err := annotators.Tar1090Annotator{URL: target}.Annotate(core.NewStore(), testutil.ReceivedMessage())
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("tar1090, %s: %s", name, err)
		}
	}
}

// A redirect may not send a request, and its headers, to another host, and no
// followed redirect tells where it came from.
func TestRedirects(t *testing.T) {
	other := testutil.NewFakeServer(t)
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, other.URL+"/landed", http.StatusTemporaryRedirect)
		case "/here":
			http.Redirect(w, r, "/landed", http.StatusTemporaryRedirect)
		}
	}
	get := func(path string) error {
		req, err := core.NewRequest("GET", f.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = core.DoRequest(req, core.ReplyLimit)
		return err
	}
	if err := get("/away"); err == nil || !strings.Contains(err.Error(), "307") {
		t.Errorf("to another host: error = %v, want one naming the 307", err)
	}
	if n := len(other.All()); n != 0 {
		t.Errorf("the other host got %d requests", n)
	}
	if err := get("/here"); err != nil {
		t.Fatal(err)
	}
	seen := f.All()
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
		from, err := core.NewRequest("GET", c.from, nil)
		if err != nil {
			t.Fatal(err)
		}
		to, err := core.NewRequest("GET", c.to, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := core.HTTPClient.CheckRedirect(to, []*http.Request{from}); (err == nil) != c.followed {
			t.Errorf("%s to %s: %v", c.from, c.to, err)
		}
	}
}
