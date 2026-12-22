package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const (
	// Longest a single outside call may take.
	httpTimeout = 15 * time.Second
	// Largest reply read from a receiver or a lookup service.
	replyLimit = 1 << 20
	// A busy tar1090 sends every aircraft it can see.
	aircraftJSONLimit = 32 << 20
)

// httpClient makes every outside HTTP call.
var httpClient = &http.Client{
	Timeout: httpTimeout,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		// A 301, 302 or 303 turns a POST into a GET and drops the body, so
		// return the redirect itself, which then counts as a failed call.
		if req.Method != via[0].Method {
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	},
}

// shutdownContext is cancelled when the program is asked to stop, which stops
// the calls in flight.
var shutdownContext = func() context.Context {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	return watchShutdown(signals, time.Second, os.Exit)
}()

// watchShutdown cancels the context on the first signal. Listening for a signal
// stops it from ending the program, and main only listens once startup is done,
// so exit after a grace period if the program is still running.
// shortcut: a fixed grace period, remove the exit when main owns shutdown.
func watchShutdown(signals <-chan os.Signal, grace time.Duration, exit func(int)) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-signals
		cancel()
		time.Sleep(grace)
		exit(130)
	}()
	return ctx
}

// Matches a URL inside other text; the groups are the parts that may be shown.
var urlInText = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)(?:[^/?#\s"']*@)?([^/?#\s"']*)[^\s"']*`)

// safeURL reduces a URL to its scheme and host.
func safeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(unreadable URL)"
	}
	return u.Scheme + "://" + u.Host
}

// redactError removes URL paths and queries from an error of the HTTP client or
// of a library using it. Discord and Telegram keep their secret there.
func redactError(err error) error {
	var urlError *url.Error
	if !errors.As(err, &urlError) {
		return err
	}
	if urlError.Op == "parse" {
		// The reason may quote part of the URL.
		return errors.New("invalid URL")
	}
	cause := urlError.Err
	switch text := cause.Error(); {
	case strings.Contains(text, "Location header"):
		cause = errors.New("the server sent an invalid redirect")
	case urlInText.MatchString(text):
		cause = errors.New(urlInText.ReplaceAllString(text, "$1$2"))
	}
	return fmt.Errorf("%s %s: %w", urlError.Op, safeURL(urlError.URL), cause)
}

// newRequest builds a request that stops when the program is asked to stop.
func newRequest(method, url string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(shutdownContext, method, url, body)
	return req, redactError(err)
}

// statusError is a reply outside 2xx. It leaves out the URL's path and query,
// and the reply body, which may repeat them.
type statusError struct {
	method, host string
	code         int
}

func (e *statusError) Error() string {
	return fmt.Sprintf("%s %s: status %d %s", e.method, e.host, e.code, http.StatusText(e.code))
}

// doRequest sends req and reads at most limit bytes of the reply. A status
// outside 2xx is a *statusError. The reply's headers are returned whenever there
// was a reply.
func doRequest(req *http.Request, limit int64) ([]byte, http.Header, error) {
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", WebhookUserAgent)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, nil, redactError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, resp.Header, &statusError{req.Method, req.URL.Host, resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, resp.Header, fmt.Errorf("reading the reply: %w", redactError(err))
	}
	if int64(len(body)) > limit {
		return nil, resp.Header, fmt.Errorf("reply is larger than %d bytes", limit)
	}
	return body, resp.Header, nil
}
