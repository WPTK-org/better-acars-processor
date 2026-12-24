package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// What the Host says of its Run.
const (
	RunStarting = "starting"
	RunStopped  = "stopped" // none was started, or it was stopped
	RunRunning  = "running"
	RunStopping = "stopping"
	RunFailed   = "failed" // the config cannot be used, or the run did not start
)

// ErrStdinRestart is why a second start is refused with -i: standard input
// cannot be interrupted, so the reader of the first run would still take lines.
var ErrStdinRestart = errors.New("the program is reading standard input, which cannot be restarted: stop it and start it again")

// HostOptions are what is set when the program starts.
type HostOptions struct {
	// Listen is ListenOff or HOST:PORT.
	Listen string
	// ProfilePort is the profiler's port, 0 for off.
	ProfilePort int
	// ProfilePortRequired is set when the port came from -profile-port or its
	// variable: a port that cannot be bound then ends the start. One from the
	// file only warns, because a file must not be able to stop the program.
	ProfilePortRequired bool
	// Interactive is -i.
	Interactive bool
	// FileListen and FileProfilePort are what the config file asks for with its
	// deprecated keys, which the status says set the value when no flag or
	// variable did.
	FileListen      string
	FileProfilePort int
	// ConfigDir is the folder of auth.json, which is the config file's folder
	// when empty.
	ConfigDir string
}

// Host lives as long as the process: the web server and what it serves. It
// starts and stops a Runner, so a new config can be applied while the server
// goes on answering.
type Host struct {
	opts HostOptions

	// life is held by Start and Stop from beginning to end, so a Stop waits
	// for a Start that is still blocking and then shuts down what it started.
	life sync.Mutex
	// endRetry, under life, ends the wait for another try at a start whose
	// database could not be opened, and late is that wait.
	endRetry context.CancelFunc
	late     sync.WaitGroup
	// mu guards the rest, and is never held while a Run starts or stops.
	mu      sync.Mutex
	runner  *Runner
	state   string
	lines   []string
	started bool
	// What the status shows of the latest start, which it goes on showing after
	// the run has stopped.
	last struct {
		id        int
		startedAt time.Time
		ids       []string
		shapes    []StepShape
		// The sources and the zone of the config that was committed, so that the
		// routes never read the settings that Start replaces.
		feeds    []core.Feed
		timezone string
	}
	warnings []string
	// The bytes the run started with, and whether any start has been made.
	running []byte
	// configGen counts the configs the Host has had as running, so that what is
	// kept of the draft is known to belong to this one.
	configGen uint64
	ranOnce   bool
	// The number of the latest start.
	runSeq int

	// The records of every run, and the streams that follow the Host.
	records *RecordStore
	hub     *eventHub
	// news is what the Host has not yet published of its sources and of its own
	// changes.
	news sourceNews
	// pubMu makes reading the status and sending it one step.
	pubMu sync.Mutex

	// The draft, the probe of the config folder and what goes with them.
	files configFiles

	// The apply, restore or reload job that runs, or the last that did. lifeCtx
	// is the Host's own lifetime, which Close ends: the watch for SIGHUP and every
	// job last no longer than it, and a job starts no Run after it.
	jobs       jobState
	lifeCtx    context.Context
	stopSignal context.CancelFunc

	authOnce sync.Once
	auth     *Auth

	// The raw lines of every run, in memory and, when it is on, in the recording.
	rawLines *Lines

	// The replay of the recording and the preview of the draft, which run in
	// children of this program.
	replay  replayState
	preview previewState

	// The requests that may hold a token, which Close waits for. closing, under
	// mu, refuses more.
	tokens  sync.WaitGroup
	closing bool

	listener  net.Listener
	closeHTTP context.CancelFunc
	served    chan struct{}
	profiler  *http.Server
}

// NewHost makes a Host that serves nothing yet.
func NewHost(opts HostOptions) *Host {
	life, stop := context.WithCancel(context.Background())
	h := &Host{opts: opts, state: RunStopped, records: NewRecordStore(time.Now()), hub: newEventHub(), rawLines: NewLines(), lifeCtx: life, stopSignal: stop, endRetry: func() {}}
	h.files.table = &config.StepTable{NextN: firstAdded(time.Now())}
	h.watchSources()
	return h
}

// run is the current Runner, nil while none is up.
func (h *Host) run() *Runner {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.runner
}

// Attach makes r the current Runner without starting anything, for tests of
// the routes.
func (h *Host) Attach(r *Runner) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.runner, h.state = r, RunRunning
	h.last.id, h.last.startedAt, h.last.ids, h.last.shapes = r.ID, r.StartedAt, r.StepIDs, r.Shapes
}

// State is RunStopped, RunRunning or RunFailed, and for a failure the lines
// that say why.
func (h *Host) State() (state string, lines []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state, append([]string(nil), h.lines...)
}

// Addr is where the web server listens, empty while it is off.
func (h *Host) Addr() string {
	if h.listener == nil {
		return ""
	}
	return h.listener.Addr().String()
}

// Serve starts the profiler, if a port is set, and the web server, unless
// Listen is off. It returns when the address is bound; a Run is not needed
// for the server to answer.
func (h *Host) Serve() error {
	if h.opts.ProfilePort != 0 {
		profiler, err := startProfiling(h.opts.ProfilePort)
		switch {
		case err != nil && h.opts.ProfilePortRequired:
			return fmt.Errorf("unable to start the profiler on port %d: %w", h.opts.ProfilePort, err)
		case err != nil:
			log.Error(core.Attention("profiling is off: %v", err))
		}
		h.profiler = profiler
	}
	h.watchReload(h.lifeCtx)
	if h.opts.Listen == "" || h.opts.Listen == ListenOff {
		return nil
	}
	listener, err := net.Listen("tcp", h.opts.Listen)
	if err != nil {
		// Nobody will call Close for a Host that did not start, and its watch
		// for SIGHUP would go on reloading the config beside the next Host.
		h.stopSignal()
		return fmt.Errorf("unable to start the HTTP server: %w", err)
	}
	// Opened now so that a setup code is logged at the start, not at the first visit.
	h.Auth()
	h.listener = listener
	at, ok := listener.Addr().(*net.TCPAddr)
	if !ok || !at.IP.IsLoopback() {
		log.Warn(core.Attention("the HTTP server on %s can be reached from other machines: it asks for a login and answers only to the host names you allow, but its traffic is not encrypted, so put HTTPS in front of it (a tunnel or a reverse proxy) before you open it beyond your own network", listener.Addr()))
	}
	log.Info(core.Content("web interface on http://%s", listener.Addr()))
	ctx, cancel := context.WithCancel(context.Background())
	h.closeHTTP = cancel
	h.served = make(chan struct{})
	go func() {
		defer close(h.served)
		ServeHTTP(ctx, listener, h.Handler())
	}()
	return nil
}

// Close ends the web server and the profiler, and returns when the requests
// have ended, those that renew or exchange a sign-in's token included, and the
// job that runs, if any, has ended: it starts no Run once Close has begun. Stop
// the Runner first.
func (h *Host) Close() {
	// Before the server, so that nothing is left running that it started.
	h.stopJobs()
	h.stopSignal()
	h.unwatchSources()
	h.jobs.close()
	h.late.Wait()
	if h.closeHTTP != nil {
		h.closeHTTP()
		<-h.served
	}
	h.waitForTokens()
	if h.profiler != nil {
		_ = h.profiler.Close()
	}
	h.rawLines.Close()
}

// configError is a config the program cannot use, which ends it with
// config.ExitConfig when there is no server to show why.
type configError struct{ error }

func (e configError) Unwrap() error { return e.error }

// ExitCode is what a start that failed with err ends the program with.
func ExitCode(err error) int {
	if errors.As(err, &configError{}) {
		return config.ExitConfig
	}
	return 1
}

// Start checks the config in data, makes it the config of the program and
// starts a Runner on it, which lasts until parent is done or Stop. dir is where
// the config's files are and name is what its messages call it. notices are
// logged first, as they are; the status tells them as statusNotices does. A
// failure is kept for State and also returned, and nothing is running after it.
// No Runner may be up: Stop it first.
func (h *Host) Start(parent context.Context, data []byte, dir, name string, notices ...string) error {
	h.life.Lock()
	defer h.life.Unlock()
	return h.startRetrying(parent, startRetryMin, data, dir, name, notices...)
}

// Restart stops the Run, if one is up, and starts another on data, with life
// held throughout: a Stop of the program cannot come between the two and find a
// Run started after it. parent that is done, or a Host that is closing, refuses
// the start and stops nothing. It returns how the stop went.
func (h *Host) Restart(parent context.Context, data []byte, dir, name string, notices ...string) (stopped Stopped, err error) {
	h.life.Lock()
	defer h.life.Unlock()
	if err := errors.Join(parent.Err(), h.lifeCtx.Err()); err != nil {
		return Stopped{}, err
	}
	stopped = h.stopLocked()
	return stopped, h.startRetrying(parent, startRetryMin, data, dir, name, notices...)
}

// The waits between two tries to open the database, which double from the first to
// the last.
var startRetryMin, startRetryMax = 5 * time.Second, time.Minute

// startRetrying is startLocked, which it calls again after wait if the database
// could not be opened: a database server often comes up after this program. Any
// other start, a stop, and the end of parent or of the Host end the wait.
//
// A server is asked first whether it takes a connection, without the lock and with
// no start: one that says nothing takes a minute, and until it answers the state
// is that of the start that failed.
func (h *Host) startRetrying(parent context.Context, wait time.Duration, data []byte, dir, name string, notices ...string) error {
	h.endRetry()
	err := h.startLocked(parent, data, dir, name, notices...)
	if !errors.Is(err, errDatabaseOpen) {
		return err
	}
	database := core.Settings.Database
	ctx, cancel := context.WithCancel(parent)
	stopWatching := context.AfterFunc(h.lifeCtx, cancel)
	h.endRetry = func() { stopWatching(); cancel() }
	h.late.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			if err := core.PingDatabase(ctx, database); err != nil {
				if ctx.Err() == nil {
					log.Warn(core.Attention("the database cannot be opened yet: %v", err))
				}
				wait = min(2*wait, startRetryMax)
				continue
			}
			// A job makes a start of its own, or leaves things as they are.
			if !h.jobs.isBusy() {
				break
			}
		}
		h.life.Lock()
		defer h.life.Unlock()
		if ctx.Err() == nil {
			log.Info(core.Content("trying again to open the database"))
			_ = h.startRetrying(parent, min(2*wait, startRetryMax), data, dir, name, notices...)
		}
	})
	return err
}

func (h *Host) startLocked(parent context.Context, data []byte, dir, name string, notices ...string) error {
	// A program that is stopping gets no Run, and none is built for it.
	if err := parent.Err(); err != nil {
		return err
	}
	if h.run() != nil {
		return errors.New("a run is already up")
	}
	// A reader of standard input cannot be stopped, so a second one would
	// double every line.
	h.mu.Lock()
	refused := h.opts.Interactive && h.started
	h.mu.Unlock()
	if refused {
		return ErrStdinRestart
	}
	// This start is a run of its own, with the next number, whether or not it
	// gets as far as running.
	h.mu.Lock()
	h.state, h.lines = RunStarting, nil
	h.runSeq++
	id := h.runSeq
	h.last.id, h.last.startedAt = id, time.Time{}
	h.running, h.ranOnce = slices.Clone(data), true
	h.configGen++
	h.mu.Unlock()
	// What a job starts its run under.
	h.jobs.mu.Lock()
	h.jobs.parent = parent
	h.jobs.mu.Unlock()
	h.publishStatus()
	// A crash may have left files of the write check, or of a write, in the config
	// folder; one that is being made now is younger than leftoverStale and stays.
	sweepLeftovers(dir, leftoverStale)
	loaded, warnings, err := config.Parse(data, dir, config.Options{Name: name})
	adjustLoaded(&loaded, err == nil && core.DryRun)
	config.Commit(loaded)
	// What the status shows holds no value of the environment, and is what the
	// draft's check says of the same config; the log, which is the operator's,
	// keeps the lines as they are.
	// shortcut: the config is parsed three times at a start (here, and twice in
	// the check); pass the first result to the check when a start becomes slow.
	checked, _ := checkAtStart(data, dir, filepath.Base(name))
	h.mu.Lock()
	// What the routes show of the config, read here, while nothing else writes it.
	h.last.feeds, h.last.timezone = core.FeedsOf(core.Settings.ACARSHub), core.ZoneName()
	h.warnings = append(statusNotices(name, notices), warningLines(checked)...)
	h.mu.Unlock()
	// A quiet LogLevel must not hide why the program will not start.
	if err != nil {
		log.SetLevel(max(log.GetLevel(), log.WarnLevel))
	}
	for _, warning := range append(slices.Clone(notices), warnings...) {
		log.Warn(core.Attention("%s", warning))
	}
	if warning := h.folderWarning(); warning != "" {
		log.Warn(core.Attention("%s", warning))
	}
	if err != nil {
		log.Error(core.Attention("%s", err))
		reasons := errorLines(checked)
		if len(reasons) == 0 {
			// The check read the config another way than the start did (a file
			// that changed between the parses): say so, with no value.
			reasons = []string{"error: " + filepath.Base(name) + " could not be loaded. The program's log has the reason."}
		}
		h.failStart(reasons)
		return configError{err}
	}
	if core.DryRun {
		// The "would send" lines are the point of it.
		log.SetLevel(max(log.GetLevel(), log.InfoLevel))
	}
	log.Info(core.Content("%s", StartupSummary(h.opts.Interactive)))
	// What the run before counted is not this run's.
	resetRunCounters()
	// Set here, for the run that follows: the recording outlives a run.
	h.rawLines.Configure(h.recordingDir(), core.Settings.Recording.KeepMegabytes)
	runner, err := startRunner(parent, h.opts.Interactive, h.records, h.rawLines, id)
	if err != nil {
		log.Error(core.Attention("unable to start: %s", err))
		lines := hideEnvironment(data, checkErrorLines(err))
		if errors.Is(err, errDatabaseOpen) {
			lines = append(lines, "The program tries again by itself.")
		}
		h.failStart(lines)
		return err
	}
	h.mu.Lock()
	// Only now is there a reader of standard input, if there is to be one.
	h.runner, h.state, h.lines, h.started = runner, RunRunning, nil, true
	h.last.startedAt, h.last.ids, h.last.shapes = runner.StartedAt, runner.StepIDs, runner.Shapes
	h.mu.Unlock()
	h.publishStatus()
	return nil
}

// checkAtStart is the check whose lines the status shows; a test replaces it.
var checkAtStart = CheckDraftBytes

// Fail records that no Run could be started because the config at path could
// not be read, for State. notices are those of the reading, told as at a start.
func (h *Host) Fail(path string, notices []string, err error) {
	h.mu.Lock()
	h.warnings = statusNotices(path, notices)
	h.mu.Unlock()
	h.fail([]string{readFailure(path, err)})
}

// failStart is Fail for a start that did not get as far as running. Nothing
// runs after it, so nothing is recorded: the recording is closed first, the one
// a run before this left open as well as the one this start set, so that the
// status Fail publishes already says it is off. What was recorded stays.
func (h *Host) failStart(lines []string) {
	h.rawLines.Configure(h.recordingDir(), 0)
	h.fail(lines)
}

func (h *Host) fail(lines []string) {
	h.mu.Lock()
	h.state, h.lines = RunFailed, lines
	h.mu.Unlock()
	h.publishStatus()
}

// Stop ends the Runner, if one is up, and returns when it has finished.
func (h *Host) Stop() {
	h.life.Lock()
	defer h.life.Unlock()
	h.stopLocked()
}

// stopLocked stops the Run and returns how that went.
func (h *Host) stopLocked() Stopped {
	h.endRetry()
	h.mu.Lock()
	runner := h.runner
	h.runner = nil
	if runner != nil {
		h.state = RunStopping
	}
	h.mu.Unlock()
	if runner == nil {
		return Stopped{}
	}
	h.publishStatus()
	stopped := runner.Stop()
	h.mu.Lock()
	h.state = RunStopped
	h.mu.Unlock()
	h.publishStatus()
	return stopped
}

// adjustLoaded applies what the command line asks of the config of this
// process, to the copy that is committed and never to a file.
func adjustLoaded(loaded *config.Loaded, dryRun bool) {
	s := &loaded.Config.ACARSProcessorSettings
	if LogFilePath != "" {
		// No escape codes in a file.
		s.ColorOutput = new(bool)
	}
	if dryRun {
		// The configured database must not have messages marked processed.
		s.Database.Enabled = false
		// Nor may it write a recording.
		s.Recording.KeepMegabytes = 0
	}
}

// checkErrorLines are the lines of err as the check prints them.
func checkErrorLines(err error) []string {
	lines, _ := checkLines(nil, err, "")
	return lines
}

// runStartedAt is when the latest run began, zero before one has.
func (h *Host) runStartedAt() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last.startedAt
}

// warningLines are the warnings among the lines of a check, without their prefix.
func warningLines(lines []string) []string {
	out := []string{}
	for _, line := range lines {
		if text, ok := strings.CutPrefix(line, "warning: "); ok {
			out = append(out, text)
		}
	}
	return out
}

// errorLines are the error lines among the lines of a check, as they are.
func errorLines(lines []string) []string {
	out := []string{}
	for _, line := range lines {
		if strings.HasPrefix(line, "error: ") {
			out = append(out, line)
		}
	}
	return out
}
