package core

import (
	"cmp"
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
	HTTPTimeout = 15 * time.Second
	// Longest a connection may take to come up. Shorter than HTTPTimeout, but
	// not than a model's Timeout.
	DialTimeout = 10 * time.Second
	// Largest reply read from a receiver or a lookup service.
	ReplyLimit = 1 << 20
	// A busy tar1090 sends every aircraft it can see.
	AircraftJSONLimit = 32 << 20
)

// A connection that does not come up fails as a dial error, which is retried,
// before httpTimeout turns it into one that says nothing about what was sent.
func init() {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		t.DialContext = guardedDial(net.Dialer{Timeout: DialTimeout, KeepAlive: 30 * time.Second})
	}
}

// HTTPClient makes every outside HTTP call.
var HTTPClient = &http.Client{
	Timeout: HTTPTimeout,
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

// Matches a URL inside other text; the groups are the parts that may be shown.
var URLInText = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)(?:[^/?#\s"']*@)?([^/?#\s"']*)[^\s"']*`)

// ShownHost is the host of an address, with its port, where it may be shown, and
// empty where it may not. A password with a / ? or # in it that is not escaped ends
// the host early, so with an @ after the host, what reads as the host can be the
// user name and the start of the password.
func ShownHost(u *url.URL) string {
	if strings.Contains(u.EscapedPath()+u.RawQuery+u.EscapedFragment(), "@") {
		return ""
	}
	return u.Host
}

const unreadableURL = "(unreadable URL)"

// safeURL reduces a URL to its scheme and host.
func safeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || ShownHost(u) == "" {
		return unreadableURL
	}
	return u.Scheme + "://" + ShownHost(u)
}

// hiddenReason is an error that can hold a part of an address: what it is can be
// asked, what it says is left out.
type hiddenReason struct{ error }

func (hiddenReason) Error() string {
	return "the reason is not shown, since the address has an @ after its host: in a password, write %2F for a /, %3F for a ? and %23 for a #"
}
func (e hiddenReason) Unwrap() error { return e.error }

// RedactError removes URL paths and queries from an error of the HTTP client or
// of a library using it. Discord and Telegram keep their secret there.
func RedactError(err error) error {
	var urlError *url.Error
	if !errors.As(err, &urlError) {
		return err
	}
	if urlError.Op == "parse" {
		// The reason may quote part of the URL.
		return errors.New("invalid URL")
	}
	cause := urlError.Err
	if u, err := url.Parse(urlError.URL); err == nil && u.Host != "" && ShownHost(u) == "" {
		return fmt.Errorf("%s %s: %w", urlError.Op, unreadableURL, hiddenReason{cause})
	}
	switch text := cause.Error(); {
	case strings.Contains(text, "Location header"):
		cause = errors.New("the server sent an invalid redirect")
	case URLInText.MatchString(text):
		cause = errors.New(URLInText.ReplaceAllString(text, "$1$2"))
	}
	return fmt.Errorf("%s %s: %w", urlError.Op, safeURL(urlError.URL), cause)
}

// NewRequest builds a request that stops when the program is asked to stop.
func NewRequest(method, url string, body io.Reader) (*http.Request, error) {
	return NewRequestFor(nil, method, url, body)
}

// NewRequestFor is NewRequest for a request of a send try. DoRequestStatus and
// the transports that wrap a library note the reply status on the try, so a
// receiver does nothing more. A nil ref notes nothing.
func NewRequestFor(ref *SendRef, method, url string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(WithSendRef(Shutdown(), ref), method, url, body)
	return req, RedactError(err)
}

type sendRefKey struct{}

// WithSendRef is ctx with the send try that the requests made with it belong to.
func WithSendRef(ctx context.Context, ref *SendRef) context.Context {
	if ref == nil {
		return ctx
	}
	return context.WithValue(ctx, sendRefKey{}, ref)
}

// NoteReplyStatus tells the send try of ctx, if it has one, what a service
// replied. The last reply noted is the one that is kept: a login or an upload
// comes before the post.
func NoteReplyStatus(ctx context.Context, code int) {
	if ref, ok := ctx.Value(sendRefKey{}).(*SendRef); ok {
		ref.status.Store(int32(code)) // #nosec G115 -- an HTTP status
	}
}

// StatusError is a reply outside 2xx. It leaves out the URL's path and query,
// and the reply body, which may repeat them.
type StatusError struct {
	// Host is ShownHost of the address.
	Method, Host string
	Code         int
	// What the Retry-After header asked for.
	RetryAfter time.Duration
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s %s: status %d %s", e.Method, cmp.Or(e.Host, unreadableURL), e.Code, http.StatusText(e.Code))
}

// ReplyError is a 2xx reply that could not be read: the server did take the
// request.
type ReplyError struct{ err error }

func (e *ReplyError) Error() string { return "reading the reply: " + e.err.Error() }
func (e *ReplyError) Unwrap() error { return e.err }

// DoRequest sends req and reads at most limit bytes of the reply. A status
// outside 2xx is a *statusError, returned with what could be read of the reply,
// for a service that says there what is wrong. The reply's headers are returned
// whenever there was a reply.
func DoRequest(req *http.Request, limit int64) ([]byte, http.Header, error) {
	body, header, _, err := DoRequestStatus(req, limit)
	return body, header, err
}

// DoRequestStatus is doRequest for a service whose kinds of success differ. It
// also returns the reply's status, 0 without a reply.
func DoRequestStatus(req *http.Request, limit int64) ([]byte, http.Header, int, error) {
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", WebhookUserAgent)
	}
	resp, err := HTTPClient.Do(req) //nolint:gosec // the addresses are from the config, and the client guards them
	if err != nil {
		return nil, nil, 0, RedactError(err)
	}
	NoteReplyStatus(req.Context(), resp.StatusCode)
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, limit))
		return body, resp.Header, resp.StatusCode, &StatusError{req.Method, ShownHost(req.URL), resp.StatusCode, RetryAfterHeader(resp.Header)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, resp.Header, resp.StatusCode, &ReplyError{RedactError(err)}
	}
	if int64(len(body)) > limit {
		return nil, resp.Header, resp.StatusCode, &ReplyError{fmt.Errorf("it is larger than %d bytes", limit)}
	}
	return body, resp.Header, resp.StatusCode, nil
}
