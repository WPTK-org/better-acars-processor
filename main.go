package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	// Named time zones must work in small containers and on Windows.
	_ "time/tzdata"

	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

var (
	config          = Config{}
	db              = new(gorm.DB)
	configFilePath  = defaultConfigPath
	logFilePath     string
	CompiledRegexes = PrecompiledRegex{}
	// Set by -dry-run: receivers are not called.
	dryRun bool

	// Set at build time with -ldflags "-X main.version=... -X main.commit=... -X main.date=...".
	// A plain "go build" leaves these at their defaults.
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

func main() {
	var generateSchema, interactive, showVersion, check, askHealth bool
	var takedownRef string
	var replayFile string
	fromEnvironment := os.Getenv(configEnv)
	if fromEnvironment != "" {
		configFilePath = fromEnvironment
	}
	flag.Usage = usage
	// flags declaration using flag package
	flag.StringVar(&configFilePath, "c", configFilePath, "Config file path. Without it, config.yaml in the working folder, or else beside the program.")
	flag.StringVar(&logFilePath, "log", "", "Write the log to this file instead of standard error. A Windows service without it writes better-acars-processor.log beside the config file.")
	flag.BoolVar(&generateSchema, "s", false, "Generate schema.json, config_all_options.yaml and default_fields.md, then exit. Run from the root of the source code.")
	flag.BoolVar(&interactive, "i", false, "Interactive - read from STDIN only.")
	flag.BoolVar(&check, "check", false, "Check the config without starting anything, then exit (78 if it cannot be used). With -s, check the generated files instead of writing them.")
	flag.StringVar(&replayFile, "replay", "", "Run saved JSON lines from this file (- for STDIN) through the config without sending or looking up anything, print totals and exit. With -dry-run, an LLM is asked and its answers printed.")
	flag.BoolVar(&dryRun, "dry-run", false, "Receive and process as usual, but log what would be sent instead of sending it. Uses a database in memory.")
	flag.BoolVar(&askHealth, "healthcheck", false, "Ask the running program's /healthz, then exit: 1 if it is unhealthy. 0 when HTTPServer.Address is not set. For the container's HEALTHCHECK.")
	flag.BoolVar(&showVersion, "version", false, "Print version, commit and build date, then exit.")
	flag.StringVar(&takedownRef, "takedown", "", "Delete a post, named by the reference the log gave when it was made (<step or digest>/<receiver>/<post ID>), then exit.")
	flag.Parse()
	configGiven := fromEnvironment != ""
	replaying, takingDown := false, false
	flag.Visit(func(f *flag.Flag) {
		configGiven = configGiven || f.Name == "c"
		replaying = replaying || f.Name == "replay"
		takingDown = takingDown || f.Name == "takedown"
	})
	// Either would otherwise start a live run that sends. flag stops at the
	// first argument that is not a flag, so later flags are lost too.
	if flag.NArg() > 0 || replaying && replayFile == "" {
		_, _ = fmt.Fprintf(flag.CommandLine.Output(), "-replay needs a file or -, and there are no other arguments than flags: %q\n\n", flag.Args())
		flag.Usage()
		os.Exit(2)
	}
	// An empty reference would start a live run, and a takedown does delete.
	if takingDown && (takedownRef == "" || replaying || dryRun) {
		_, _ = fmt.Fprintln(flag.CommandLine.Output(), "-takedown needs a reference, and does not go with -replay or -dry-run")
		flag.Usage()
		os.Exit(2)
	}
	if program, err := os.Executable(); err == nil && !configGiven {
		configFilePath = findConfig(filepath.Dir(program))
	}

	if showVersion {
		fmt.Printf("better-acars-processor %s (commit %s, built %s)\n", version, commit, date)
		os.Exit(0)
	}

	// Generate schema only and then exit
	if generateSchema {
		checkGeneratedOnly = check
		var updated bool
		updated = GenerateSchema() || updated
		updated = GenerateDocs() || updated
		if updated {
			log.Info(Content("Files are not up to date, exiting with nonzero status"))
			os.Exit(100)
		}
		os.Exit(0)
	}

	if askHealth {
		os.Exit(healthcheck(os.Stdout))
	}

	if check {
		os.Exit(checkConfig(os.Stdout))
	}

	if takedownRef != "" {
		os.Exit(runTakedown(os.Stdout, takedownRef))
	}

	serveWith := func(ctx context.Context) int { return runProgram(ctx, interactive, replayFile) }
	if code, isService := runAsService(serveWith); isService {
		os.Exit(code)
	}
	os.Exit(serveWith(context.Background()))
}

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
		config.ACARSProcessorSettings.ColorOutput = new(bool)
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
		config.ACARSProcessorSettings.Database.Enabled = false
		// The "would send" lines are the point of it.
		log.SetLevel(max(log.GetLevel(), log.InfoLevel))
	}
	log.Info(Content("%s", startupSummary(interactive)))
	if config.ACARSProcessorSettings.ProfilingPort != 0 {
		server := profilingServer(config.ACARSProcessorSettings.ProfilingPort)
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
