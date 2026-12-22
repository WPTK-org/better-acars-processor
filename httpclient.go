package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	// Longest a single outside call may take.
	httpTimeout = 15 * time.Second
	// Longest a connection may take to come up. Shorter than every request's
	// limit.
	dialTimeout = 10 * time.Second
	// Largest reply read from a receiver or a lookup service.
	replyLimit = 1 << 20
	// A busy tar1090 sends every aircraft it can see.
	aircraftJSONLimit = 32 << 20
)

// A connection that does not come up fails as a dial error, which is retried,
// before httpTimeout turns it into one that says nothing about what was sent.
func init() {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		t.DialContext = (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext
	}
}

// httpClient makes every outside HTTP call.
var httpClient = &http.Client{
	Timeout: httpTimeout,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		// A 301, 302 or 303 turns a POST into a GET and drops the body, so
		// return the redirect itself, which then counts as a failed call.
		// A redirect to another host is returned the same way.
		downgraded := via[0].URL.Scheme == "https" && req.URL.Scheme != "https"
		if req.Method != via[0].Method || req.URL.Host != via[0].URL.Host || downgraded {
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		// The path or query of the last URL may hold a secret.
		req.Header.Del("Referer")
		return nil
	},
}

// shutdownContext is cancelled when the program stops and work in flight has
// had its time, which cancels the calls. main sets it before anything makes a
// call.
var shutdownContext = context.Background()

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
	// What the Retry-After header asked for.
	retryAfter time.Duration
}

func (e *statusError) Error() string {
	return fmt.Sprintf("%s %s: status %d %s", e.method, e.host, e.code, http.StatusText(e.code))
}

// replyError is a 2xx reply that could not be read: the server did take the
// request.
type replyError struct{ err error }

func (e *replyError) Error() string { return "reading the reply: " + e.err.Error() }
func (e *replyError) Unwrap() error { return e.err }

// doRequest sends req and reads at most limit bytes of the reply. A status
// outside 2xx is a *statusError, returned with what could be read of the reply,
// for a service that says there what is wrong. The reply's headers are returned
// whenever there was a reply.
func doRequest(req *http.Request, limit int64) ([]byte, http.Header, error) {
	body, header, _, err := doRequestStatus(req, limit)
	return body, header, err
}

// doRequestStatus is doRequest for a service whose kinds of success differ. It
// also returns the reply's status, 0 without a reply.
func doRequestStatus(req *http.Request, limit int64) ([]byte, http.Header, int, error) {
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", WebhookUserAgent)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, nil, 0, redactError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, limit))
		return body, resp.Header, resp.StatusCode, &statusError{req.Method, req.URL.Host, resp.StatusCode, retryAfterHeader(resp.Header)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, resp.Header, resp.StatusCode, &replyError{redactError(err)}
	}
	if int64(len(body)) > limit {
		return nil, resp.Header, resp.StatusCode, &replyError{fmt.Errorf("it is larger than %d bytes", limit)}
	}
	return body, resp.Header, resp.StatusCode, nil
}
