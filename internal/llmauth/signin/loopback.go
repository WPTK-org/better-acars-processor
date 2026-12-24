package signin

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// Listener waits on this machine for the browser to be sent back.
type Listener struct {
	// URL is the redirect address to start the session with.
	URL    string
	ln     net.Listener
	path   string
	server *http.Server
}

// Listen takes a free port of 127.0.0.1 for a sign-in to provider.
func Listen(ctx context.Context, provider string) (*Listener, error) {
	var config net.ListenConfig
	ln, err := config.Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("unable to listen on this machine: %w", err)
	}
	// Each service's documented form. OpenRouter names localhost, which a
	// browser also tries at 127.0.0.1.
	host, path := "127.0.0.1", "/auth/callback"
	switch provider {
	case OpenRouter:
		host, path = "localhost", "/callback"
	case Gemini:
		path = "/"
	}
	port := ln.Addr().(*net.TCPAddr).Port
	address := fmt.Sprintf("http://%s:%d", host, port)
	if path != "/" {
		address += path
	}
	return &Listener{URL: address, ln: ln, path: path}, nil
}

// Wait gives the address the browser was sent to for this session, once. A
// request of another session, or without its state, is turned away. OpenRouter
// sends no state when the person refuses: that is said on the page alone, as
// any page can send the browser here.
func (l *Listener) Wait(s *Session) <-chan string {
	got := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != l.path || q.Get("state") != s.state {
			why := "This is not the sign-in that was started."
			if s.request.Provider == OpenRouter && r.URL.Path == l.path && !q.Has("state") && !q.Has("code") {
				why = "The sign-in was refused. The program still waits: open the address it printed again to allow it, or press Ctrl+C there to stop."
			}
			http.Error(w, why, http.StatusBadRequest)
			return
		}
		select {
		case got <- l.URL + "?" + r.URL.RawQuery:
		default:
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, "Done. Close this window and look at the program for the result.\n")
	})
	l.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = l.server.Serve(l.ln) }()
	return got
}

// Close stops listening, letting a reply in hand be sent.
func (l *Listener) Close() {
	if l.server == nil {
		_ = l.ln.Close()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = l.server.Shutdown(ctx)
}
