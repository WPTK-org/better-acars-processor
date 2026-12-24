package core

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptrace"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
	log "github.com/sirupsen/logrus"
)

// Times a request is sent again after the service was busy or the connection
// failed, within the call's Timeout.
const llmRetries = 2

// LLMRetryDelay is the wait before the first of them when the service asks for
// none, doubled for each one after. Tests shorten it.
var LLMRetryDelay = 500 * time.Millisecond

// connectionError is a request that got no reply.
type connectionError struct {
	err error
	// No connection came up, so nothing was sent.
	unsent bool
}

func (e connectionError) Error() string { return e.err.Error() }
func (e connectionError) Unwrap() error { return e.err }

// exchange asks the service and returns the text of its reply, trying again
// where that can help and again allows it. logged has the replies logged. count
// is called before each request is sent, and what it returns with the outcome.
func exchange(ctx context.Context, client *http.Client, auth llmauth.Authorizer, e LLMEndpoint, body []byte, logged bool,
	count func() (func(tokens int64, err error), error), again func() bool,
) (string, error) {
	var (
		last error
		// The headers of a request whose key was refused.
		refused http.Header
		renewed bool
		retries int
	)
	wire := e.wire()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, wire.url(e), bytes.NewReader(body))
		if err != nil {
			return "", RedactError(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", WebhookUserAgent)
		wire.headers(e, req.Header)
		if err := auth.Authorize(ctx, req, body); err != nil {
			return "", fmt.Errorf("unable to sign in: %w", err)
		}
		// The same key would be refused again.
		if refused != nil && maps.EqualFunc(refused, req.Header, slices.Equal) {
			return "", last
		}
		refused = nil
		settle, err := count()
		if err != nil {
			return "", cmp.Or(last, err)
		}
		sent := req.Header.Clone()
		reply, err := post(client, req, wire, e, auth, logged)
		settle(reply.tokens, err)
		if err == nil {
			return reply.text, nil
		}
		last = err
		var status *StatusError
		renew := !renewed && errors.As(err, &status) && (status.Code == http.StatusUnauthorized || status.Code == http.StatusForbidden)
		if renew {
			auth.Invalidate(sent)
		}
		// A streamed request is sent once: a renewed token is for the next call.
		if _, once := wire.(streamingWire); once || !again() {
			return "", err
		}
		if renew {
			renewed, refused = true, sent
			continue
		}
		wait, ok := retryWait(ctx, err, retries)
		if !ok {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", err
		case <-time.After(wait):
		}
		retries++
	}
}

// retryWait is how long to wait before sending again, if that may help and
// there is time for it. A timeout is never tried again: the service may still be
// at work.
func retryWait(ctx context.Context, err error, retries int) (time.Duration, bool) {
	wait := LLMRetryDelay << retries
	var status *StatusError
	var connection connectionError
	var timeout net.Error
	var operation *net.OpError
	switch {
	case retries >= llmRetries || ctx.Err() != nil:
		return 0, false
	case errors.As(err, &status):
		switch status.Code {
		// 529 is Anthropic's overloaded.
		case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, 529:
		default:
			return 0, false
		}
		if status.RetryAfter > 0 {
			wait = status.RetryAfter
		}
	case !errors.As(err, &connection), errors.As(err, &timeout) && timeout.Timeout(),
		errors.Is(err, ErrLeavesMachine), errors.Is(err, ErrBlockedAddress):
		return 0, false
	case !errors.As(err, &operation) && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, syscall.ECONNRESET):
		return 0, false
	}
	deadline, ok := ctx.Deadline()
	return wait, !ok || time.Until(deadline) > wait
}

// llmRetryAfter reads how long the service asks to wait, in milliseconds where
// it says so.
func llmRetryAfter(h http.Header) time.Duration {
	if ms := HeaderWait(h, "Retry-After-Ms", time.Millisecond); ms > 0 {
		return ms
	}
	return RetryAfterHeader(h)
}

// post sends req and reads the reply. No error repeats the reply's body, which
// for a status outside 2xx is read only by a provider's failure.
func post(client *http.Client, req *http.Request, wire wireFormat, e LLMEndpoint, auth llmauth.Authorizer, logged bool) (llmReply, error) {
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	if err != nil {
		return llmReply{}, connectionError{RedactError(err), !connected.Load()}
	}
	defer func() { _ = resp.Body.Close() }()
	if reader, ok := auth.(llmauth.DateReader); ok {
		reader.ReadDate(resp.Header.Get("Date"))
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		status := &StatusError{req.Method, ShownHost(req.URL), resp.StatusCode, llmRetryAfter(resp.Header)}
		stream, streaming := wire.(streamingWire)
		// Some services say how long to wait only in the body, of which
		// nothing else is kept.
		if delay := llmProviders[e.Provider].retryDelay; delay != nil && resp.StatusCode == http.StatusTooManyRequests && status.RetryAfter == 0 {
			if raw, err := io.ReadAll(io.LimitReader(resp.Body, LLMReplyLimit)); err == nil {
				status.RetryAfter = delay(raw)
			}
		}
		var body []byte
		if failure := llmProviders[e.Provider].failure; failure != nil || resp.StatusCode == http.StatusNotFound {
			body, _ = io.ReadAll(io.LimitReader(resp.Body, LLMReplyLimit))
		}
		// A 404 is the model only when the service says so: a wrong base path answers 404 too.
		unknown := resp.StatusCode == http.StatusNotFound && unknownModel(body, e.Model)
		if streaming {
			failed := stream.refused(status)
			if unknown {
				failed = WithCause(failed, CauseModel)
			}
			return llmReply{}, failed
		}
		if failure := llmProviders[e.Provider].failure; failure != nil {
			if why := failure(resp.StatusCode, body); why != nil {
				return llmReply{}, fmt.Errorf("%w: %w", status, why)
			}
		}
		var failed error = status
		if hint := statusHint(e, resp.StatusCode); hint != "" {
			failed = fmt.Errorf("%w: %s", status, hint)
		}
		if unknown {
			failed = WithCause(failed, CauseModel)
		}
		return llmReply{}, failed
	}
	if stream, ok := wire.(streamingWire); ok {
		reply, err := stream.read(resp.Body)
		if logged {
			log.Info(Aside("LLM reply: %s", reply.text))
		}
		return judged(reply, err)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, LLMReplyLimit+1))
	if err != nil {
		return llmReply{}, RedactError(err)
	}
	if len(raw) > LLMReplyLimit {
		return llmReply{}, fmt.Errorf("the reply is larger than %d bytes", LLMReplyLimit)
	}
	if logged {
		log.Info(Aside("LLM reply: %s", raw))
	}
	return judged(wire.parse(raw))
}

// oneOrList reads the body of an error, which Google's OpenAI-compatible
// addresses put in a list.
func oneOrList[T any](body []byte) []T {
	var list []T
	if json.Unmarshal(body, &list) == nil {
		return list
	}
	var one T
	if json.Unmarshal(body, &one) != nil {
		return nil
	}
	return []T{one}
}

// unknownModel is whether the body of a 404 says the model is not known: the
// code services give for it, or a message that names the model and says model.
// The raw body is not searched, since a wrong base path may echo the model in
// the path. Nothing of the body is kept.
func unknownModel(body []byte, model string) bool {
	if model == "" {
		return false
	}
	model = strings.ToLower(model)
	// The word model, then the name with no '/' between. Google writes
	// models/<name>, without the publisher. A path that was echoed back does so
	// too, but goes on after the name.
	named := regexp.MustCompile(`model[^/]*` + regexp.QuoteMeta(model) + "|models/" + regexp.QuoteMeta(path.Base(model)) + "(?:[\\s\"'`]|$)")
	type reply struct {
		Error json.RawMessage `json:"error"`
	}
	for _, r := range oneOrList[reply](body) {
		var failure struct {
			Code    any    `json:"code"`
			Type    string `json:"type"`
			Message string `json:"message"`
		}
		// xAI's error is the message itself.
		if json.Unmarshal(r.Error, &failure.Message) != nil && json.Unmarshal(r.Error, &failure) != nil {
			continue
		}
		if failure.Code == "model_not_found" || failure.Type == "model_not_found" || named.MatchString(strings.ToLower(failure.Message)) {
			return true
		}
	}
	return false
}

// judged adds the errors for a reply that was read but cannot be used.
func judged(reply llmReply, err error) (llmReply, error) {
	switch {
	case err != nil:
	case reply.cutOff:
		err = errCutOff
	case reply.refused:
		err = errRefused
	}
	return reply, err
}

// statusHint says what to check after a status.
func statusHint(e LLMEndpoint, code int) string {
	hints := llmProviders[e.Provider].hints
	if e.cloudClaude() {
		hints = claudeCloudHints[e.Provider]
	}
	if hint := cmp.Or(hints[code], llmAuthMethods[e.Auth].hints[code]); hint != "" {
		return hint
	}
	switch {
	case code == http.StatusBadRequest:
		return "check that the model takes structured replies, and ReasoningEffort and Temperature"
	case code == http.StatusUnauthorized:
		return "the service does not accept the key: check APIKey or APIKeyFile, and Provider"
	case code == http.StatusForbidden:
		return "check that the APIKey or APIKeyFile's owner may use this model"
	case code == http.StatusNotFound:
		return "check the model's name and that URL ends in the API's base, such as /v1"
	case code == http.StatusTooManyRequests:
		return "the service's rate or spending limit is reached"
	case code >= 500:
		return "the service is in trouble, which usually passes"
	}
	return ""
}
