package app

import (
	"fmt"
	"net"
	"net/http"
	"net/http/pprof"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// profilingServer serves the Go profiler to this machine only, on its own mux.
// A heap profile holds resolved secrets, so a request whose Host is not a
// loopback name, as from a page using DNS rebinding, is refused.
func profilingServer(port int) *http.Server {
	mux := http.NewServeMux()
	// Index also serves the named profiles, such as heap and goroutine.
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return &http.Server{
		Addr: fmt.Sprintf("127.0.0.1:%d", port),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !loopbackHost(r.Host) {
				http.Error(w, "the profiler only answers to a loopback name", http.StatusForbidden)
				return
			}
			mux.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          serverErrors,
	}
}

// startProfiling serves the profiler on 127.0.0.1:port until the process ends.
// A port that cannot be bound is returned as an error, for the caller to decide.
func startProfiling(port int) (*http.Server, error) {
	server := profilingServer(port)
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return nil, err
	}
	log.Info(core.Content("Enabling debug profiling on http://%s", server.Addr))
	go func() {
		if err := server.Serve(listener); err != http.ErrServerClosed {
			log.Error(core.Attention("profiling stopped: %v", err))
		}
	}()
	return server, nil
}
