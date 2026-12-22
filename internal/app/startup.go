package app

import (
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
)

// ConfigEnv names the config file when -c is not given.
const ConfigEnv = "ACARS_PROCESSOR_CONFIG"

func Usage() {
	out := flag.CommandLine.Output()
	_, _ = fmt.Fprintf(out, `better-acars-processor %s filters, annotates and passes on ACARS and VDLM2 messages.

Usage: better-acars-processor [flags]

`, BuildVersion)
	flag.PrintDefaults()
	_, _ = fmt.Fprintf(out, "\nThe config file is the one -c names, or else $%s, or else %s.\n", ConfigEnv, core.DefaultConfigPath)
}

// StartupSummary says what is about to run. It holds no address, key or other
// setting that could be secret.
func StartupSummary(interactive bool) string {
	s := core.Settings
	var sources, rs []string
	if interactive {
		sources = []string{"stdin"}
	} else {
		for _, f := range core.FeedsOf(s.ACARSHub) {
			if f.Used() {
				sources = append(sources, f.Name)
			}
		}
	}
	var sending []receivers.ReceiverStep
	for _, step := range config.Active.Steps {
		sending = append(sending, step.Send)
	}
	for _, send := range append(sending, config.Active.Digest.Send) {
		for _, r := range send.Modules() {
			if block := r.Info().Block; r.Configured() && !slices.Contains(rs, block) {
				rs = append(rs, block)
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
		BuildVersion, BuildCommit, BuildDate, core.ConfigFilePath, len(config.Active.Steps), list(sources), list(rs), database)
}
