package app

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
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
// code: 1 only when it answers that it is unhealthy, or not at all. With the
// server off there is nothing to ask. It asks where -listen, the variable or
// the config file's deprecated HTTPServer.Address says, as the program would.
// A container's HEALTHCHECK is a separate process that does not get the flags
// the program was started with, so for it only the variable (and the file) carry
// over: a program started with -listen must also be given the variable. The image
// sets it. The answer is the status code: without a session /healthz says only
// "down" or "not running", and the lines that name the source are for a session.
func Healthcheck(out io.Writer) int {
	address, err := ResolveListen(ListenFlag, os.Getenv(ListenEnv), "")
	if err == nil && ListenFlag == "" && os.Getenv(ListenEnv) == "" {
		// Only the file may say otherwise. Without a usable file it is the default.
		if _, loadErr := config.LoadConfig(); loadErr == nil {
			address, err = ResolveListen("", "", core.Settings.HTTPServer.Address) //nolint:staticcheck // exercises the deprecated key, which still works
		}
	}
	if err != nil {
		_, _ = fmt.Fprintln(out, "unhealthy:", err)
		return 1
	}
	if address == ListenOff {
		_, _ = fmt.Fprintln(out, "not checked: the web server is off")
		return 0
	}
	url, err := HealthURL(address)
	if err != nil {
		_, _ = fmt.Fprintln(out, "unhealthy: the listen address:", err)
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
