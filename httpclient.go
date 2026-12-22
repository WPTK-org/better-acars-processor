package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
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
var httpClient = &http.Client{Timeout: httpTimeout}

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

// newRequest builds a request that stops when the program is asked to stop.
func newRequest(method, url string, body io.Reader) (*http.Request, error) {
	return http.NewRequestWithContext(shutdownContext, method, url, body)
}

// doRequest sends req and reads at most limit bytes of the reply.
func doRequest(req *http.Request, limit int64) ([]byte, *http.Response, error) {
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", WebhookUserAgent)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, resp, fmt.Errorf("reading the reply: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, resp, fmt.Errorf("reply is larger than %d bytes", limit)
	}
	return body, resp, nil
}
