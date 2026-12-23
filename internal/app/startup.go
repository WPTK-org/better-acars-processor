package app

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"sigs.k8s.io/yaml"
)

// ConfigEnv names the config file when -c is not given.
const ConfigEnv = "ACARS_PROCESSOR_CONFIG"

const (
	// ListenEnv gives the address of the web server when -listen is not given.
	ListenEnv = "ACARS_PROCESSOR_LISTEN"
	// ProfilePortEnv gives the profiler's port when -profile-port is not given.
	ProfilePortEnv = "ACARS_PROCESSOR_PROFILE_PORT"
	// ListenOff turns the web server off.
	ListenOff = "off"
)

// DefaultListen is where the web server listens when nothing says otherwise.
// A variable only so that a test can point it at a server of its own.
var DefaultListen = "127.0.0.1:15580"

// The start-only settings: the flags, which win over the variables, which win
// over the deprecated settings in the config file. They are read once, so
// applying a config never changes them.
var (
	// ListenFlag is -listen.
	ListenFlag string
	// ProfilePortFlag is -profile-port.
	ProfilePortFlag int
)

// ResolveListen is the address of the web server, or ListenOff: the first of
// the flag, the variable and the file's HTTPServer.Address that is set, else
// the default. An address that is not HOST:PORT is an error.
func ResolveListen(flagValue, envValue, fileValue string) (string, error) {
	listen := DefaultListen
	for _, value := range []string{flagValue, envValue, fileValue} {
		if value = strings.TrimSpace(value); value != "" {
			listen = value
			break
		}
	}
	if strings.EqualFold(listen, ListenOff) {
		return ListenOff, nil
	}
	if _, port, err := net.SplitHostPort(listen); err != nil {
		return "", fmt.Errorf("the listen address %q is not HOST:PORT such as 127.0.0.1:15580, or off", listen)
	} else if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return "", fmt.Errorf("the listen address %q is not HOST:PORT such as 127.0.0.1:15580, or off", listen)
	}
	return listen, nil
}

// ResolveProfilePort is the port of the profiler, 0 for off: the first of the
// flag, the variable and the file's ProfilingPort that is not 0. asked is true
// when the flag or the variable gave it: only they may stop the start over it.
func ResolveProfilePort(flagValue int, envValue string, fileValue int) (port int, asked bool, err error) {
	if flagValue < 0 || flagValue > 65535 {
		return 0, false, fmt.Errorf("-profile-port %d is not from 0 to 65535", flagValue)
	}
	if flagValue != 0 {
		return flagValue, true, nil
	}
	if envValue = strings.TrimSpace(envValue); envValue != "" {
		port, err := strconv.Atoi(envValue)
		if err != nil || port < 0 || port > 65535 {
			return 0, false, errors.New(ProfilePortEnv + " is not a port from 0 to 65535")
		}
		if port != 0 {
			return port, true, nil
		}
	}
	return fileValue, false, nil
}

func Usage() {
	out := flag.CommandLine.Output()
	_, _ = fmt.Fprintf(out, `better-acars-processor %s filters, annotates and passes on ACARS and VDLM2 messages.

Usage: better-acars-processor [flags]

`, BuildVersion)
	flag.PrintDefaults()
	_, _ = fmt.Fprintf(out, "\nThe config file is the one -c names, or else $%s, or else %s.\n", ConfigEnv, core.DefaultConfigPath)
	_, _ = fmt.Fprintf(out, "The web server's address is -listen, or else $%s, or else %s. off turns it off.\n", ListenEnv, DefaultListen)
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

// startOnlyKeys reads the address and the profiler port the config file asks
// for, from a file that the loader refused, so that a mistake elsewhere in it
// does not move the web server that has to say what the mistake is. Anything
// it cannot read, or an address that is not one, is left out.
func startOnlyKeys(data []byte) (address string, profilePort int) {
	var file struct {
		ACARSProcessorSettings struct {
			HTTPServer    struct{ Address string }
			ProfilingPort int
		}
	}
	if yaml.Unmarshal(data, &file) != nil {
		return "", 0
	}
	address = file.ACARSProcessorSettings.HTTPServer.Address
	// The check says what is wrong with it; the page that says so is served on
	// the address the flag, the variable or the default gives.
	if _, err := ResolveListen("", "", address); err != nil {
		address = ""
	}
	return address, file.ACARSProcessorSettings.ProfilingPort
}
