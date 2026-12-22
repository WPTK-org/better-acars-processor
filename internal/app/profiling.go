package main

import (
	"fmt"
	"net/http"
	"net/http/pprof"
	"time"
)

// profilingServer serves the Go profiler to this machine only, on its own mux.
func profilingServer(port int) *http.Server {
	mux := http.NewServeMux()
	// Index also serves the named profiles, such as heap and goroutine.
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return &http.Server{
		Addr:              fmt.Sprintf("127.0.0.1:%d", port),
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
}
