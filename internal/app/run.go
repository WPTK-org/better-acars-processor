package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// What the build set, passed in by main.
var BuildVersion, BuildCommit, BuildDate = "dev", "unknown", "unknown"

// LogFilePath is the -log flag.
var LogFilePath string

// RunProgram runs the program until a signal or the end of parent, and returns the
// exit code.
func RunProgram(parent context.Context, interactive bool, replayFile string) int {
	if LogFilePath != "" {
		file, err := openLogFile(LogFilePath)
		if err != nil {
			log.Error(core.Attention("unable to open the log file: %v", err))
			return 1
		}
		defer func() { _ = file.Close() }()
		log.SetOutput(file)
		// A crash is written there too, as a service has nowhere else.
		if err := debug.SetCrashOutput(file, debug.CrashOptions{}); err != nil {
			log.Warn(core.Attention("crashes will not be logged: %v", err))
		}
	}
	data, warnings, err := config.ReadFile(core.ConfigFilePath, false)
	loaded := config.Loaded{Regexes: core.PrecompiledRegex{}}
	if err == nil {
		var parseWarnings []string
		loaded, parseWarnings, err = config.Parse(data, filepath.Dir(core.ConfigFilePath), config.Options{Name: core.ConfigFilePath})
		warnings = append(warnings, parseWarnings...)
	}
	if LogFilePath != "" {
		// No escape codes in a file.
		loaded.Config.ACARSProcessorSettings.ColorOutput = new(bool)
	}
	config.Commit(loaded)
	// A quiet LogLevel must not hide why the program will not start.
	if err != nil {
		log.SetLevel(max(log.GetLevel(), log.WarnLevel))
	}
	for _, warning := range warnings {
		log.Warn(core.Attention("%s", warning))
	}
	if err != nil {
		log.Error(core.Attention("%s", err))
		return config.ExitConfig
	}
	if replayFile != "" {
		// Only the totals: the log for each message would bury them.
		log.SetLevel(min(log.GetLevel(), log.WarnLevel))
		return Replay(replayFile, os.Stdout)
	}
	if core.DryRun {
		// The configured database must not have messages marked processed.
		core.Settings.Database.Enabled = false
		// The "would send" lines are the point of it.
		log.SetLevel(max(log.GetLevel(), log.InfoLevel))
	}
	log.Info(core.Content("%s", StartupSummary(interactive)))
	if core.Settings.ProfilingPort != 0 {
		server := profilingServer(core.Settings.ProfilingPort)
		log.Info(core.Content("Enabling debug profiling on http://%s", server.Addr))
		go func() {
			log.Error(core.Attention("profiling stopped: %v", server.ListenAndServe()))
		}()
	}
	// Cancelled on the first signal from the OS, which stops the intake.
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Cancelled later, for work that does not finish in time.
	// After the first signal the OS default applies again, so a second one ends
	// the program even while the start is still blocked.
	go func() {
		<-ctx.Done()
		stop()
	}()
	work, cancelWork := context.WithCancel(context.Background())
	defer cancelWork()
	core.ShutdownContext = work
	err = Run(ctx, func() (func(), error) {
		q, err := LoadSavedMessages(ctx, interactive)
		if err != nil {
			return nil, err
		}
		return func() {
			if err := q.Shutdown(cancelWork, core.ShutdownGrace); err != nil {
				log.Error(core.Attention("unable to close the database: %v", err))
			}
		}, nil
	})
	if err != nil {
		log.Error(core.Attention("unable to start: %s", err))
		return 1
	}
	return 0
}

// CheckConfig reads the config file, prints what is wrong with it and returns
// the exit code.
func CheckConfig(out io.Writer) int {
	data, warnings, err := config.ReadFile(core.ConfigFilePath, false)
	if err != nil {
		lines, exit := checkLines(warnings, err, core.ConfigFilePath)
		printLines(out, lines)
		return exit
	}
	lines, exit := CheckBytes(data, filepath.Dir(core.ConfigFilePath), core.ConfigFilePath)
	// The notice about an old config path comes before the rest.
	printLines(out, append(prefixed("warning: ", warnings), lines...))
	return exit
}

// CheckBytes checks a config as the program would load it, without changing
// anything of the program, and returns what -check prints, line by line, and
// the exit code (config.ExitConfig when it cannot be used). name is what the
// lines call the config, usually its path.
func CheckBytes(data []byte, dir, name string) (lines []string, exit int) {
	_, warnings, err := config.Parse(data, dir, config.Options{Name: name})
	return checkLines(warnings, err, name)
}

func checkLines(warnings []string, err error, name string) (lines []string, exit int) {
	lines = prefixed("warning: ", warnings)
	if err != nil {
		for _, line := range strings.Split(err.Error(), "\n") {
			lines = append(lines, "error: "+line)
		}
		return lines, config.ExitConfig
	}
	return append(lines, name+" can be used"), 0
}

func prefixed(prefix string, texts []string) (lines []string) {
	for _, text := range texts {
		lines = append(lines, prefix+text)
	}
	return lines
}

func printLines(out io.Writer, lines []string) {
	for _, line := range lines {
		_, _ = fmt.Fprintln(out, line)
	}
}

// RunTakedown loads the config, deletes the post ref names and returns the exit
// code.
func RunTakedown(out io.Writer, ref string) int {
	if _, err := config.LoadConfig(); err != nil {
		_, _ = fmt.Fprintln(out, "error:", err)
		return config.ExitConfig
	}
	core.ConfigureLogging()
	state := core.NewStore()
	defer state.Close()
	if err := Takedown(state, ref); err != nil {
		_, _ = fmt.Fprintln(out, "error: not taken down:", err)
		return 1
	}
	_, _ = fmt.Fprintln(out, "taken down", ref)
	return 0
}

// Run starts the program, waits until ctx is cancelled and calls what start
// returned to shut it down. A stop that comes while start is still blocking
// waits for it to return and then shuts down what it started, so nothing is
// left running behind a Run that has returned.
func Run(ctx context.Context, start func() (shutdown func(), err error)) error {
	type result struct {
		shutdown func()
		err      error
	}
	started := make(chan result, 1)
	go func() {
		shutdown, err := start()
		started <- result{shutdown, err}
	}()
	var r result
	select {
	case r = <-started:
	case <-ctx.Done():
		r = <-started
	}
	if r.err != nil {
		// A start that gave up because of the stop is a clean stop.
		if ctx.Err() != nil && errors.Is(r.err, context.Canceled) {
			return nil
		}
		return r.err
	}
	<-ctx.Done()
	if r.shutdown != nil {
		r.shutdown()
	}
	return nil
}
