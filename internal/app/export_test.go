package app

import (
	"flag"
	"slices"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// Run is the Host's current Runner, for tests in app_test.
func (h *Host) Run() *Runner { return h.run() }

// StartOnlyKeys is startOnlyKeys, for tests in app_test.
var StartOnlyKeys = startOnlyKeys

// WriteJSON is writeJSON, for tests in app_test.
var WriteJSON = writeJSON

// Records is the Host's store of records, for tests in app_test.
func (h *Host) Records() *RecordStore { return h.records }

// SetNextStep sets the number that the next step a draft adds is given, for tests
// in app_test: it is another one each time the program is started.
func (h *Host) SetNextStep(n int) { h.files.table = &config.StepTable{NextN: n} }

// FirstAdded is firstAdded, for tests in app_test.
var FirstAdded = firstAdded

// SetEventTimes sets how often a stream is pinged and given the status, and
// returns what puts them back.
func SetEventTimes(ping, status time.Duration) (restore func()) {
	oldPing, oldStatus := eventPingEvery, eventStatusEvery
	eventPingEvery, eventStatusEvery = ping, status
	return func() { eventPingEvery, eventStatusEvery = oldPing, oldStatus }
}

// PublishStatus sends the status to the open streams, as a change does.
func (h *Host) PublishStatus() { h.publishStatus() }

// SetFeeds sets the sources the status lists, which a start takes from the
// config.
func (h *Host) SetFeeds(feeds []core.Feed) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.last.feeds = feeds
}

// ServeDatagrams is serveDatagrams, for tests in app_test.
var ServeDatagrams = serveDatagrams

// SetStartRetry sets the first and the longest wait before another try to open the
// database.
func SetStartRetry(first, longest time.Duration) (restore func()) {
	oldMin, oldMax := startRetryMin, startRetryMax
	startRetryMin, startRetryMax = first, longest
	return func() { startRetryMin, startRetryMax = oldMin, oldMax }
}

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

// SetRunning makes data the config the Host says runs, without starting a run.
func (h *Host) SetRunning(data []byte) {
	h.mu.Lock()
	h.running, h.ranOnce = slices.Clone(data), true
	h.configGen++
	h.mu.Unlock()
}

// UseWriteProbe replaces the probe that tries to write in the config folder,
// and returns what puts the real one back.
func UseWriteProbe(probe func(dir string) error) (restore func()) {
	old := writeProbe
	writeProbe = probe
	return func() { writeProbe = old }
}

// UseDeviceOf replaces the lookup of the number of the file system of a path.
func UseDeviceOf(lookup func(path string) (uint64, bool)) (restore func()) {
	old := deviceOf
	deviceOf = lookup
	return func() { deviceOf = old }
}

// UseUsersCanRead replaces the look at the folder's access list.
func UseUsersCanRead(look func(dir string) bool) (restore func()) {
	old := usersCanRead
	usersCanRead = look
	return func() { usersCanRead = old }
}

// SweepLeftovers is sweepLeftovers, for tests in app_test.
var SweepLeftovers = sweepLeftovers

// ConfigBlock is configBlock, for tests in app_test.
var ConfigBlock = configBlock

// UseProbeEvery sets how long the status goes on with the answer of the last
// look at the config folder, and returns what puts it back.
func UseProbeEvery(d time.Duration) (restore func()) {
	old := probeEvery
	probeEvery = d
	return func() { probeEvery = old }
}

// SetLLMTestCap sets the longest a connection test from the web page may take,
// and returns what puts it back.
func SetLLMTestCap(d time.Duration) (restore func()) {
	old := llmTestCap
	llmTestCap = d
	return func() { llmTestCap = old }
}

// UseCheckAtStart replaces the check whose lines the status shows after a start.
func UseCheckAtStart(check func(data []byte, dir, name string) ([]string, int)) (restore func()) {
	old := checkAtStart
	checkAtStart = check
	return func() { checkAtStart = old }
}

// TakeUnwritten makes a database the one that marks are written to, as a start does.
var TakeUnwritten = takeUnwritten

// WriteUnwritten is one try to write the marks that failed.
var WriteUnwritten = writeUnwritten

// DigestText is what a digest of the messages from from up to to says.
var DigestText = digestText

// ServeHealth is /healthz while a run is up.
var ServeHealth = serveHealth

// DatabaseWrote notes how a write went, as Save does.
var DatabaseWrote = databaseWrote

// ConvertOldAcknowledge is the step of Migrate that rewrites old block numbers.
func ConvertOldAcknowledge() error { return convertOldAcknowledge() }
