package app

import (
	"flag"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// Run is the Host's current Runner, for tests in app_test.
func (h *Host) Run() *Runner { return h.run() }

// StartOnlyKeys is startOnlyKeys, for tests in app_test.
var StartOnlyKeys = startOnlyKeys

// Records is the Host's store of records, for tests in app_test.
func (h *Host) Records() *RecordStore { return h.records }

// SetEventTimes sets how often a stream is pinged and given the status, and
// returns what puts them back.
func SetEventTimes(ping, status time.Duration) (restore func()) {
	oldPing, oldStatus := eventPingEvery, eventStatusEvery
	eventPingEvery, eventStatusEvery = ping, status
	return func() { eventPingEvery, eventStatusEvery = oldPing, oldStatus }
}

// SetFeeds sets the sources the status lists, which a start takes from the
// config.
func (h *Host) SetFeeds(feeds []core.Feed) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.last.feeds = feeds
}

// ServeDatagrams is serveDatagrams, for tests in app_test.
var ServeDatagrams = serveDatagrams

// EventClients is how many event streams are open, for tests in app_test.
func (h *Host) EventClients() int {
	h.hub.mu.Lock()
	defer h.hub.mu.Unlock()
	return len(h.hub.clients)
}

// UseCommandLine makes fs the flags the status reads, and returns what puts the
// real ones back.
func UseCommandLine(fs *flag.FlagSet) (restore func()) {
	old := commandLine
	commandLine = fs
	return func() { commandLine = old }
}

// SetLLMTestCap sets the longest a connection test from the web page may take,
// and returns what puts it back.
func SetLLMTestCap(d time.Duration) (restore func()) {
	old := llmTestCap
	llmTestCap = d
	return func() { llmTestCap = old }
}
