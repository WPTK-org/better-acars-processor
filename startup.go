package main

import (
	"flag"
	"fmt"
	"slices"
	"strings"
)

// configEnv names the config file when -c is not given.
const configEnv = "ACARS_PROCESSOR_CONFIG"

func usage() {
	out := flag.CommandLine.Output()
	_, _ = fmt.Fprintf(out, `better-acars-processor %s filters, annotates and passes on ACARS and VDLM2 messages.

Usage: better-acars-processor [flags]

`, version)
	flag.PrintDefaults()
	_, _ = fmt.Fprintf(out, "\nThe config file is the one -c names, or else $%s, or else %s.\n", configEnv, defaultConfigPath)
}

// startupSummary says what is about to run. It holds no address, key or other
// setting that could be secret.
func startupSummary(interactive bool) string {
	s := config.ACARSProcessorSettings
	var sources, receivers []string
	if interactive {
		sources = []string{"stdin"}
	} else {
		if s.ACARSHub.ACARS.Host != "" && s.ACARSHub.ACARS.Port != 0 {
			sources = append(sources, "acars")
		}
		if s.ACARSHub.VDLM2.Host != "" && s.ACARSHub.VDLM2.Port != 0 {
			sources = append(sources, "vdlm2")
		}
	}
	var sending []ReceiverStep
	for _, step := range config.Steps {
		sending = append(sending, step.Send)
	}
	for _, send := range append(sending, config.Digest.Send) {
		for _, r := range send.modules() {
			if block := r.info().block; r.Configured() && !slices.Contains(receivers, block) {
				receivers = append(receivers, block)
			}
		}
	}
	database := "memory"
	if s.Database.Enabled && (s.Database.Type != "sqlite" || s.Database.SQLiteDatabasePath != ":memory:") {
		database = s.Database.Type
	}
	list := func(names []string) string {
		if len(names) == 0 {
			return "none"
		}
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("better-acars-processor %s (commit %s, built %s): config %s, %d steps, sources: %s, receivers: %s, database: %s",
		version, commit, date, configFilePath, len(config.Steps), list(sources), list(receivers), database)
}
