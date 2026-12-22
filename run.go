package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"

	log "github.com/sirupsen/logrus"
)

// What the build set, passed in by main.
var buildVersion, buildCommit, buildDate = "dev", "unknown", "unknown"

// logFilePath is the -log flag.
var logFilePath string

// runProgram runs the program until a signal or the end of parent, and returns the
// exit code.
func runProgram(parent context.Context, interactive bool, replayFile string) int {
	if logFilePath != "" {
		file, err := openLogFile(logFilePath)
		if err != nil {
			log.Error(Attention("unable to open the log file: %v", err))
			return 1
		}
		defer func() { _ = file.Close() }()
		log.SetOutput(file)
		// A crash is written there too, as a service has nowhere else.
		if err := debug.SetCrashOutput(file, debug.CrashOptions{}); err != nil {
			log.Warn(Attention("crashes will not be logged: %v", err))
		}
	}
	warnings, err := LoadConfig()
	if logFilePath != "" {
		// No escape codes in a file.
		Settings.ColorOutput = new(bool)
	}
	ConfigureLogging()
	// A quiet LogLevel must not hide why the program will not start.
	if err != nil {
		log.SetLevel(max(log.GetLevel(), log.WarnLevel))
	}
	for _, warning := range warnings {
		log.Warn(Attention("%s", warning))
	}
	if err != nil {
		log.Error(Attention("%s", err))
		return exitConfig
	}
	if replayFile != "" {
		// Only the totals: the log for each message would bury them.
		log.SetLevel(min(log.GetLevel(), log.WarnLevel))
		return replay(replayFile, os.Stdout)
	}
	if dryRun {
		// The configured database must not have messages marked processed.
		Settings.Database.Enabled = false
		// The "would send" lines are the point of it.
		log.SetLevel(max(log.GetLevel(), log.InfoLevel))
	}
	log.Info(Content("%s", startupSummary(interactive)))
	if Settings.ProfilingPort != 0 {
		server := profilingServer(Settings.ProfilingPort)
		log.Info(Content("Enabling debug profiling on http://%s", server.Addr))
		go func() {
			log.Error(Attention("profiling stopped: %v", server.ListenAndServe()))
		}()
	}
	// Cancelled on the first signal from the OS, which stops the intake.
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Cancelled later, for work that does not finish in time.
	work, cancelWork := context.WithCancel(context.Background())
	defer cancelWork()
	shutdownContext = work
	err = run(ctx, func() (func(), error) {
		q, err := LoadSavedMessages(ctx, interactive)
		if err != nil {
			return nil, err
		}
		return func() {
			stop() // a second signal ends the program at once
			if err := q.shutdown(cancelWork, shutdownGrace); err != nil {
				log.Error(Attention("unable to close the database: %v", err))
			}
		}, nil
	})
	if err != nil {
		log.Error(Attention("unable to start: %s", err))
		return 1
	}
	return 0
}

// checkConfig loads the config, prints what is wrong with it and returns the
// exit code.
func checkConfig(out io.Writer) int {
	warnings, err := LoadConfig()
	for _, warning := range warnings {
		_, _ = fmt.Fprintln(out, "warning:", warning)
	}
	if err != nil {
		for _, line := range strings.Split(err.Error(), "\n") {
			_, _ = fmt.Fprintln(out, "error:", line)
		}
		return exitConfig
	}
	_, _ = fmt.Fprintf(out, "%s can be used\n", configFilePath)
	return 0
}

// runTakedown loads the config, deletes the post ref names and returns the exit
// code.
func runTakedown(out io.Writer, ref string) int {
	if _, err := LoadConfig(); err != nil {
		_, _ = fmt.Fprintln(out, "error:", err)
		return exitConfig
	}
	ConfigureLogging()
	state := newStore()
	defer state.close()
	if err := takedown(state, ref); err != nil {
		_, _ = fmt.Fprintln(out, "error: not taken down:", err)
		return 1
	}
	_, _ = fmt.Fprintln(out, "taken down", ref)
	return 0
}

// run starts the program, waits until ctx is cancelled and calls what start
// returned to shut it down. A stop also ends a start that is still blocking.
func run(ctx context.Context, start func() (shutdown func(), err error)) error {
	type result struct {
		shutdown func()
		err      error
	}
	started := make(chan result, 1)
	go func() {
		shutdown, err := start()
		started <- result{shutdown, err}
	}()
	select {
	case r := <-started:
		if r.err != nil {
			return r.err
		}
		<-ctx.Done()
		r.shutdown()
	case <-ctx.Done():
	}
	return nil
}
