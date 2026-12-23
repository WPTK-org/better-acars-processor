package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// What the Host says of its Run.
const (
	RunStopped = "stopped" // none was started, or it was stopped
	RunRunning = "running"
	RunFailed  = "failed" // the config cannot be used, or the run did not start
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
	// ConfigDir is the folder of auth.json, which is the config file's folder
	// when empty.
	ConfigDir string
}

// Host lives as long as the process: the web server and what it serves. It
// starts and stops a Runner, so a new config can be applied while the server
// goes on answering.
type Host struct {
	opts HostOptions
	// LoopbackOnly refuses a Host header that is not this machine. Serve sets
	// it when the address is a loopback one.
	LoopbackOnly bool

	// life is held by Start and Stop from beginning to end, so a Stop waits
	// for a Start that is still blocking and then shuts down what it started.
	life sync.Mutex
	// mu guards the rest, and is never held while a Run starts or stops.
	mu      sync.Mutex
	runner  *Runner
	state   string
	lines   []string
	started bool

	authOnce sync.Once
	auth     *Auth

	listener  net.Listener
	closeHTTP context.CancelFunc
	served    chan struct{}
	profiler  *http.Server
}

// NewHost makes a Host that serves nothing yet.
func NewHost(opts HostOptions) *Host {
	return &Host{opts: opts, state: RunStopped}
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
	if h.opts.Listen == "" || h.opts.Listen == ListenOff {
		return nil
	}
	listener, err := net.Listen("tcp", h.opts.Listen)
	if err != nil {
		return fmt.Errorf("unable to start the HTTP server: %w", err)
	}
	// Opened now so that a setup code is logged at the start, not at the first visit.
	h.Auth()
	h.listener = listener
	at, ok := listener.Addr().(*net.TCPAddr)
	h.LoopbackOnly = ok && at.IP.IsLoopback()
	if !h.LoopbackOnly {
		log.Warn(core.Attention("the HTTP server on %s is not limited to this machine: message text and positions are readable without a login", listener.Addr()))
	}
	log.Info(core.Content("serving health, metrics and recent messages on http://%s", listener.Addr()))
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
// have ended. Stop the Runner first.
func (h *Host) Close() {
	if h.closeHTTP != nil {
		h.closeHTTP()
		<-h.served
	}
	if h.profiler != nil {
		_ = h.profiler.Close()
	}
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
// logged first. A failure is kept for State and also returned, and nothing is
// running after it. No Runner may be up: Stop it first.
func (h *Host) Start(parent context.Context, data []byte, dir, name string, notices ...string) error {
	h.life.Lock()
	defer h.life.Unlock()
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
	loaded, warnings, err := config.Parse(data, dir, config.Options{Name: name})
	adjustLoaded(&loaded, err == nil && core.DryRun)
	config.Commit(loaded)
	// A quiet LogLevel must not hide why the program will not start.
	if err != nil {
		log.SetLevel(max(log.GetLevel(), log.WarnLevel))
	}
	for _, warning := range append(slices.Clone(notices), warnings...) {
		log.Warn(core.Attention("%s", warning))
	}
	if err != nil {
		log.Error(core.Attention("%s", err))
		h.Fail(err)
		return configError{err}
	}
	if core.DryRun {
		// The "would send" lines are the point of it.
		log.SetLevel(max(log.GetLevel(), log.InfoLevel))
	}
	log.Info(core.Content("%s", StartupSummary(h.opts.Interactive)))
	// What the run before counted is not this run's.
	resetRunCounters()
	runner, err := startRunner(parent, h.opts.Interactive)
	if err != nil {
		log.Error(core.Attention("unable to start: %s", err))
		h.Fail(err)
		return err
	}
	h.mu.Lock()
	// Only now is there a reader of standard input, if there is to be one.
	h.runner, h.state, h.lines, h.started = runner, RunRunning, nil, true
	h.mu.Unlock()
	return nil
}

// Fail records that no Run could be started, for State.
func (h *Host) Fail(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.state, h.lines = RunFailed, checkErrorLines(err)
}

// Stop ends the Runner, if one is up, and returns when it has finished.
func (h *Host) Stop() {
	h.life.Lock()
	defer h.life.Unlock()
	h.mu.Lock()
	runner := h.runner
	h.runner = nil
	if h.state == RunRunning {
		h.state = RunStopped
	}
	h.mu.Unlock()
	if runner != nil {
		runner.Stop()
	}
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
	}
}

// checkErrorLines are the lines of err as the check prints them.
func checkErrorLines(err error) []string {
	lines, _ := checkLines(nil, err, "")
	return lines
}
