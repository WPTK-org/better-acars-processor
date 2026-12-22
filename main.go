package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"

	"net/http"
	_ "net/http/pprof"
)

var (
	config          = Config{}
	db              = new(gorm.DB)
	configFilePath  = "config.yaml"
	CompiledRegexes = PrecompiledRegex{}

	// Set at build time with -ldflags "-X main.version=... -X main.commit=... -X main.date=...".
	// A plain "go build" leaves these at their defaults.
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

func main() {
	var generateSchema, interactive, showVersion bool
	// flags declaration using flag package
	flag.StringVar(&configFilePath, "c", configFilePath, "Config file path.")
	flag.BoolVar(&generateSchema, "s", false, "Generate schema.json, then exit.")
	flag.BoolVar(&interactive, "i", false, "Interactive - read from STDIN only.")
	flag.BoolVar(&showVersion, "version", false, "Print version, commit and build date, then exit.")
	flag.Parse()

	if showVersion {
		fmt.Printf("better-acars-processor %s (commit %s, built %s)\n", version, commit, date)
		os.Exit(0)
	}

	// Generate schema only and then exit
	if generateSchema {
		var updated bool
		updated = GenerateSchema() || updated
		updated = GenerateDocs() || updated
		if updated {
			log.Info(Content("Files have changed, exiting with nonzero status"))
			os.Exit(100)
		}
		os.Exit(0)
	}

	warnings, err := LoadConfig()
	ConfigureLogging()
	for _, warning := range warnings {
		log.Warn(Attention("%s", warning))
	}
	if err != nil {
		log.Error(Attention("%s", err))
		os.Exit(exitConfig)
	}
	log.Info(Content("better-acars-processor %s (commit %s, built %s)", version, commit, date))
	if config.ACARSProcessorSettings.ProfilingPort != 0 {
		addr := fmt.Sprintf("localhost:%d", config.ACARSProcessorSettings.ProfilingPort)
		log.Info(Content("Enabling debug profiling on http://%s", addr))
		go func() {
			log.Println(http.ListenAndServe(addr, nil))
		}()
	}
	// Cancelled on the first signal from the OS, which also stops the calls in
	// flight.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdownContext = ctx
	err = run(ctx, func() error { return LoadSavedMessages(ctx, interactive) })
	if err != nil {
		log.Fatal(Attention("unable to start: %s", err))
	}
}

// run starts the program and waits until ctx is cancelled. A stop also ends a
// start that is still blocking.
func run(ctx context.Context, start func() error) error {
	failed := make(chan error, 1)
	go func() {
		if err := start(); err != nil {
			failed <- err
		}
	}()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		return nil
	}
}
