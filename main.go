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

	// Set at build time with -ldflags "-X main.version=... -X main.commit=... -X main.date=...".
	// A plain "go build" leaves these at their defaults.
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

func main() {
	var generateSchema, interactive, showVersion, check bool
	// flags declaration using flag package
	flag.StringVar(&configFilePath, "c", configFilePath, "Config file path. Without it, config.yaml in the working folder, or else beside the program.")
	flag.StringVar(&logFilePath, "log", "", "Write the log to this file instead of standard error. A Windows service without it writes better-acars-processor.log beside the config file.")
	flag.BoolVar(&generateSchema, "s", false, "Generate schema.json, config_all_options.yaml and default_fields.md, then exit. Run from the root of the source code.")
	flag.BoolVar(&interactive, "i", false, "Interactive - read from STDIN only.")
	flag.BoolVar(&check, "check", false, "Check the config without starting anything, then exit (78 if it cannot be used). With -s, check the generated files instead of writing them.")
	flag.BoolVar(&showVersion, "version", false, "Print version, commit and build date, then exit.")
	flag.Parse()
	configGiven := false
	flag.Visit(func(f *flag.Flag) { configGiven = configGiven || f.Name == "c" })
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

	if check {
		os.Exit(checkConfig(os.Stdout))
	}

	serveWith := func(ctx context.Context) int { return serve(ctx, interactive) }
	if code, isService := runAsService(serveWith); isService {
		os.Exit(code)
	}
	os.Exit(serveWith(context.Background()))
}

// serve runs the program until a signal or the end of parent, and returns the
// exit code.
func serve(parent context.Context, interactive bool) int {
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
	log.Info(Content("better-acars-processor %s (commit %s, built %s)", version, commit, date))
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
