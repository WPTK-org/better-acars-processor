package app

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// Shorter than the time the Dockerfile's HEALTHCHECK allows.
const healthTimeout = 5 * time.Second

// HealthURL is where the program that listens on address answers for its
// health, from the same machine.
func HealthURL(address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", err
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz", nil
}

// Healthcheck asks the running program for its /healthz and returns the exit
// code: 1 only when it answers that it is unhealthy, or not at all. Without an
// HTTP server, or a config to find it in, there is nothing to ask.
func Healthcheck(out io.Writer) int {
	if _, err := config.LoadConfig(); err != nil {
		_, _ = fmt.Fprintln(out, "not checked: the config cannot be read:", err)
		return 0
	}
	address := core.Settings.HTTPServer.Address
	if address == "" {
		_, _ = fmt.Fprintln(out, "not checked: HTTPServer.Address is not set")
		return 0
	}
	url, err := HealthURL(address)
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
