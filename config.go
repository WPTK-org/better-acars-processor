package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"

	"github.com/fatih/color"
	log "github.com/sirupsen/logrus"
	"gomodules.xyz/envsubst"
	"sigs.k8s.io/yaml"
)

func ConfigureLogging() {
	log.SetFormatter(&log.TextFormatter{
		FullTimestamp:    true,
		ForceColors:      config.ACARSProcessorSettings.ColorOutput,
		DisableTimestamp: config.ACARSProcessorSettings.LogHideTimestamps,
	})
	loglevel := strings.ToLower(config.ACARSProcessorSettings.LogLevel)
	if l, err := log.ParseLevel(loglevel); err == nil {
		log.SetLevel(l)
	} else {
		log.SetLevel(log.InfoLevel)
	}
	if config.ACARSProcessorSettings.ColorOutput {
		color.NoColor = false
	}
}

// exitConfig is the exit code for a config the program cannot use.
const exitConfig = 78

// LoadConfig reads configFilePath into config. The warnings are things to fix
// that do not stop the program; err lists everything that does.
func LoadConfig() (warnings []string, err error) {
	cb, err := os.ReadFile(configFilePath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("config file %q not found: copy config_example.yaml or pass -c: %w", configFilePath, err)
	}
	if err != nil {
		return nil, err
	}

	// Replace environment variables, if present
	warnings = unsetVariables(string(cb))
	envEvalYaml, err := envsubst.EvalEnv(string(cb))
	if err != nil {
		return warnings, fmt.Errorf("unable to replace environment variables: %w", err)
	}

	decode, keyWarnings := checkKeys([]byte(envEvalYaml))
	warnings = append(warnings, keyWarnings...)

	// Marshal the YAML config into the config struct
	if err := yaml.Unmarshal(decode, &config); err != nil {
		return warnings, fmt.Errorf("unable to read %s: %w", configFilePath, err)
	}

	// Every problem is reported, not only the first.
	invalid := checkOptions(config)
	warnings = append(warnings, renameOldOptions(&config)...)
	applyDefaults(&config)
	warnings = append(warnings, stepWarnings(config)...)

	// Each step with a duplicate window remembers its own messages.
	for i := range config.Steps {
		if b := &config.Steps[i].Filter.Builtin; b.DuplicateWindowSeconds > 0 {
			b.duplicates = newDuplicateMemory()
		}
	}

	// Since the regexes will stay the same, compile them once rather than every time a regex step is called
	return warnings, errors.Join(invalid, compileRegexes(config))
}

// checkOptions reports options with values that make no sense.
func checkOptions(c Config) (errs error) {
	s := c.ACARSProcessorSettings
	for _, number := range []struct {
		name  string
		value int
	}{
		{"MessageQueueSize", s.MessageQueueSize},
		{"ACARSHub.MaxConcurrentRequests", s.ACARSHub.MaxConcurrentRequests},
	} {
		if number.value < 0 {
			errs = errors.Join(errs, fmt.Errorf("%s: %d is negative (0 means the default)", number.name, number.value))
		}
	}
	for i, step := range c.Steps {
		b := step.Filter.Builtin
		if b.DuplicateWindowSeconds < 0 {
			errs = errors.Join(errs, fmt.Errorf("step %d: DuplicateWindowSeconds: %d is negative (0 turns it off)", i+1, b.DuplicateWindowSeconds))
		}
		if b.MaxAgeSeconds < 0 {
			errs = errors.Join(errs, fmt.Errorf("step %d: MaxAgeSeconds: %d is negative (0 turns it off)", i+1, b.MaxAgeSeconds))
		}
		for _, annotator := range []struct{ name, reference string }{
			{"Tar1090", step.Annotate.Tar1090.ReferenceGeolocation},
			{"ADSB", step.Annotate.ADSB.ReferenceGeolocation},
		} {
			if annotator.reference == "" {
				continue // no distance fields
			}
			if _, err := parseLatLon(annotator.reference); err != nil {
				errs = errors.Join(errs, fmt.Errorf("step %d: %s: %w", i+1, annotator.name, err))
			}
		}
	}
	return errs
}

// renameOldOptions moves options given by their old names to the new ones, so
// the filters only know the new names. checkKeys reports the old names.
func renameOldOptions(c *Config) (warnings []string) {
	for i := range c.Steps {
		b := &c.Steps[i].Filter.Builtin
		rename := func(oldName, newName string, oldValue, newValue *float64) {
			if *oldValue == 0 {
				return
			}
			if *newValue == 0 {
				*newValue = *oldValue
			} else {
				warnings = append(warnings, fmt.Sprintf("step %d: both %s and %s are set, using %s", i+1, oldName, newName, newName))
			}
			*oldValue = 0
		}
		rename("AboveSignaldBm", "AboveSignaldB", &b.AboveSignaldBm, &b.AboveSignaldB)
		rename("BelowSignaldBm", "BelowSignaldB", &b.BelowSignaldBm, &b.BelowSignaldB)
	}
	return warnings
}

// compileRegexes fills CompiledRegexes with every regex the filter steps use
// and reports each one that does not compile.
func compileRegexes(c Config) (errs error) {
	for i, step := range c.Steps {
		builtin := step.Filter.Builtin
		for option, terms := range map[string][]string{
			"RequireRegexMatches":    builtin.RequireRegexMatches.Terms,
			"RequireAllRegexMatches": builtin.RequireAllRegexMatches,
		} {
			for _, term := range terms {
				if CompiledRegexes[term] != nil {
					continue
				}
				exp, err := regexp.Compile(term)
				if err != nil {
					errs = errors.Join(errs, fmt.Errorf("step %d: %s: %q: %w", i+1, option, term, err))
					continue
				}
				CompiledRegexes[term] = exp
			}
		}
	}
	return errs
}

// Special message format internal to ACARS-Processor. Not ACARS/VDLM2 specific.
// These are the fields and values that are given to receviers.
type APMessage map[string]any

// Main configuration for acars-processor. Have fun!
type Config struct {
	// These control acars-processor itself.
	ACARSProcessorSettings ACARSProcessorSettings `jsonschema:"required"`
	// Actions to take on messages in the order they should be taken.
	Steps []ProcessingStep
}

type ACARSProcessorSettings struct {
	// Force whether or not color output is used.
	ColorOutput bool `json:",omitempty" jsonschema:"default=true" default:"true"`
	// Database configuration
	Database ACARSProcessorDatabaseConfig `json:",omitempty"`
	// Set logging verbosity.
	LogLevel string `json:",omitempty" jsonschema:"default=info" default:"info"`
	// Port to listen on for profiling (example: http://localhost:6060/debug/pprof/heap)
	ProfilingPort int `json:",omitempty" jsonschema:"default=0" default:"6060"`
	// How many messages to queue. If your steps take a long time, recommend no less than 1000. Works out to about 1KB memory used per message (this may become outdated).
	MessageQueueSize int `json:",omitempty" jsonschema:"default=1000" default:"1000"`
	// Whether to refrain from printing timestamps in logs.
	LogHideTimestamps bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// ACARSHub connection settings.
	ACARSHub ACARSHubConfig `jsonschema:"required"`
}

type ACARSProcessorDatabaseConfig struct {
	// Whether or not to use a database to save messages.
	Enabled bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Type of database to use
	Type string `json:"" jsonschema:"example=sqlite,example=mariadb" default:"sqlite"`
	// Connection string (if using an external database)
	ConnectionString string `json:",omitempty" jsonschema:"example=user:pass@tcp(127.0.0.1:3306)/dbname?charset=utf8mb4&parseTime=True&loc=Local" default:"user:pass@tcp(127.0.0.1:3306)/dbname?charset=utf8mb4&parseTime=True&loc=Local"`
	// Path to the database file (if using SQLITE). Unset or "" means ./messages.db; ":memory:" keeps the database in memory.
	SQLiteDatabasePath string `json:",omitempty" jsonschema:"default=./messages.db" default:"./messages.db"`
}

type ACARSHubConfig struct {
	// ACARS-specific settings when connecting to ACARSHub.
	ACARS ACARSConnectionConfig
	// VDLM2-specific settings when connecting to ACARSHub.
	VDLM2 VDLM2ConnectionConfig
	// Maximum number of requests from ACARSHub to process at once.
	MaxConcurrentRequests int `jsonschema:"default=1" default:"1"`
	// Which messages are kept when they are received.
	Intake IntakeConfig
}

type ACARSJSONConnection struct {
	// IP or DNS to your ACARSHub instance serving JSON data from a particular port.
	Host string `jsonschema:"required,default=acars_router" default:"acars_router"`
}

type ACARSConnectionConfig struct {
	Module `json:"-"`
	ACARSJSONConnection
	// ACARS JSON port.
	Port int `jsonschema:"required,default=15550" default:"15550"`
	// Only provide these fields to configured steps.
	SelectedFields []string
}

type VDLM2ConnectionConfig struct {
	Module `json:"-"`
	ACARSJSONConnection
	// VDLM2 JSON port.
	Port int `jsonschema:"required,default=15555" default:"15555"`
	// Only provide these fields to configured steps.
	SelectedFields []string
}

// A module is a standard component of a ProcessingStep. Source (internal only
// such as ACARS/VDLM2 feeders), Annotator, Filter, Receiver are all components
// of their ProcessingSteps.
type Module interface {
	// How the module should be named in logs and elsewhere
	Name() string
	// Returns whether or not the Filterer is configured for a given step.
	Configured() bool
	// Used to generate the exhaustive all-option config
	GetDefaultFields() []string
}

// Here we add some extra fields for convenience and to have common
// fields between ACARS and VDLM2 when each has a different measuring unit
// Only ACARS and VDLM2, there probably won't be more sources.
type Source interface {
	Prepare() APMessage
}

// An Annotator provides annotations to received messages. Annotations here just
// means additional fields and values.
type Annotator interface {
	Module
	Annotate(APMessage) (APMessage, error)
}

// Filterers evaluate fields provided by previous steps they are compatible
// with (like "ACARSMessage.AircraftGeolocation"). If the message is not
// filtered, it proceeds to the next step.
type Filterer interface {
	Module
	// The main entrypoint into a Filterer, returns true if the message
	// should be filtered.
	Filter(APMessage) (filter bool, reason string, err error)
}

// Receivers are destinations where annotated and filtered messages are sent.
// An example is a webhook.
type Receiver interface {
	Module
	Send(APMessage) error
}

type ProcessingStep struct {
	// Apply one or more filters in this step
	Filter FilterStep `json:",omitempty"`
	// Add annotations from one or more annotators in this step
	Annotate AnnotateStep `json:",omitempty"`
	// Send the message to one or more receivers in this step
	Send ReceiverStep `json:",omitempty"`
}

type FilterStep struct {
	// Built-in filters
	Builtin BuiltinFilter
	// Remove all but these fields for this filter step. You can have a filter step that only selects fields.
	SelectedFields []string
}

type AnnotateStep struct {
	// Look up geolocation, including distance from a reference point to aircraft, from a tar1090 instance (which can be self-hosted)
	Tar1090 Tar1090Annotator
	// 	// Look up geolocation, including distance from a reference point to aircraft, from ADSB-Exchange
	ADSB ADSBExchangeAnnotator
}

type ReceiverStep struct {
	// Send messages to a Discord channel using a webhook created from that channel.
	Discord DiscordReceiver
	// Create posts with messages using Mastodon.
	Mastodon MastodonReceiver
	// Send messages to NewRelic as a custom event type.
	NewRelic NewRelicReceiver
	// Generic webhook receiver. Please read README for how to use custom payloads.
	Webhook WebHookReceiver
}

type PrecompiledRegex map[string]*regexp.Regexp
