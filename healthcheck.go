package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// Shorter than the time the Dockerfile's HEALTHCHECK allows.
const healthTimeout = 5 * time.Second

// healthURL is where the program that listens on address answers for its
// health, from the same machine.
func healthURL(address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", err
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz", nil
}

// healthcheck asks the running program for its /healthz and returns the exit
// code: 1 only when it answers that it is unhealthy, or not at all. Without an
// HTTP server, or a config to find it in, there is nothing to ask.
func healthcheck(out io.Writer) int {
	if _, err := LoadConfig(); err != nil {
		_, _ = fmt.Fprintln(out, "not checked: the config cannot be read:", err)
		return 0
	}
	address := config.ACARSProcessorSettings.HTTPServer.Address
	if address == "" {
		_, _ = fmt.Fprintln(out, "not checked: HTTPServer.Address is not set")
		return 0
	}
	url, err := healthURL(address)
	if err != nil {
		_, _ = fmt.Fprintln(out, "unhealthy: HTTPServer.Address:", err)
		return 1
	}
	// The program itself is asked: no proxy, and no outbound address guard.
	client := &http.Client{Timeout: healthTimeout, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Get(url)
	if err != nil {
		_, _ = fmt.Fprintln(out, "unhealthy:", err)
		return 1
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_, _ = fmt.Fprintf(out, "%s", body)
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
