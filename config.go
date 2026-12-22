package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
	"gomodules.xyz/envsubst"
	"sigs.k8s.io/yaml"
)

func ConfigureLogging() {
	log.SetFormatter(&log.TextFormatter{
		FullTimestamp:    true,
		ForceColors:      colorOutput(),
		DisableColors:    !colorOutput(),
		DisableTimestamp: config.ACARSProcessorSettings.LogHideTimestamps,
	})
	loglevel := strings.ToLower(config.ACARSProcessorSettings.LogLevel)
	if l, err := log.ParseLevel(loglevel); err == nil {
		log.SetLevel(l)
	} else {
		log.SetLevel(log.InfoLevel)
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

	// Marshal the YAML config into the config struct. A value of the wrong type
	// is left unset and the rest is still read, so the checks below can run.
	var wrongType *json.UnmarshalTypeError
	decodeErr := yaml.Unmarshal(decode, &config)
	if decodeErr != nil {
		decodeErr = fmt.Errorf("unable to read %s: %w", configFilePath, decodeErr)
		if !errors.As(decodeErr, &wrongType) {
			return warnings, decodeErr
		}
	}

	warnings = append(warnings, renameOldOptions(&config)...)
	unreadable := readSecretFiles(&config, filepath.Dir(configFilePath))
	// Every problem is reported, not only the first.
	invalid := errors.Join(unreadable, checkOptions(config))
	if invalid != nil {
		invalid = fmt.Errorf("bad option in %s:\n%w", configFilePath, invalid)
	}
	applyDefaults(&config)
	warnings = append(warnings, stepWarnings(config)...)

	// Each step with a duplicate window remembers its own messages.
	for i := range config.Steps {
		if b := &config.Steps[i].Filter.Builtin; b.DuplicateWindowSeconds > 0 {
			b.duplicates = newDuplicateMemory()
		}
	}

	// Since the regexes will stay the same, compile them once rather than every time a regex step is called
	if err := compileRegexes(config); err != nil {
		invalid = errors.Join(invalid, fmt.Errorf("bad regex in %s:\n%w", configFilePath, err))
	}
	return warnings, errors.Join(decodeErr, invalid)
}

// checkOptions reports options with values that make no sense.
func checkOptions(c Config) (errs error) {
	s := c.ACARSProcessorSettings
	errs = checkSettings(s)
	for i, step := range c.Steps {
		for _, err := range checkFilter(step.Filter.Builtin) {
			errs = errors.Join(errs, fmt.Errorf("step %d: %w", i+1, err))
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
		for _, address := range []struct{ name, value string }{
			{"Tar1090: URL", step.Annotate.Tar1090.URL},
			{"Discord: URL", step.Send.Discord.URL},
			{"Webhook: URL", step.Send.Webhook.URL},
			{"Mastodon: Server", step.Send.Mastodon.Server},
		} {
			// The value is not repeated: it can hold a token.
			if address.value != "" && !isWebAddress(address.value) {
				errs = errors.Join(errs, fmt.Errorf("step %d: %s is not an http:// or https:// address", i+1, address.name))
			}
		}
		for _, receiver := range []struct {
			name   string
			public PublicPosting
		}{
			{"Discord", step.Send.Discord.PublicPosting},
			{"Webhook", step.Send.Webhook.PublicPosting},
			{"Mastodon", step.Send.Mastodon.PublicPosting},
			{"NewRelic", step.Send.NewRelic.PublicPosting},
		} {
			if receiver.public.Public && !receiver.public.AllowUnredactedPublic {
				errs = errors.Join(errs, fmt.Errorf("step %d: %s is Public and messages are sent as received: set AllowUnredactedPublic: true there to accept that", i+1, receiver.name))
			}
		}
		for _, tpl := range []struct {
			receiver Receiver
			field    string
			text     string
		}{
			{step.Send.Discord, "Discord: MessageGoTemplate", step.Send.Discord.MessageGoTemplate},
			{step.Send.Webhook, "Webhook: PayloadGoTemplate", step.Send.Webhook.PayloadGoTemplate},
			{step.Send.Mastodon, "Mastodon: PostGoTemplate", step.Send.Mastodon.PostGoTemplate},
		} {
			if _, err := parseTemplate(tpl.receiver.Name(), tpl.text); err != nil {
				errs = errors.Join(errs, fmt.Errorf("step %d: %s: %w", i+1, tpl.field, err))
			}
		}
		if v := step.Send.Discord.TimestampStyle; v != "" && !slices.Contains(timestampStyles, v) {
			errs = errors.Join(errs, fmt.Errorf("step %d: Discord: TimestampStyle %q is not one of %s", i+1, v, strings.Join(timestampStyles, ", ")))
		}
		if n := step.Send.Mastodon.MaxCharacters; n < 0 {
			errs = errors.Join(errs, fmt.Errorf("step %d: Mastodon: MaxCharacters: %d is negative", i+1, n))
		}
		if v := step.Send.Mastodon.Visibility; v != "" && !slices.Contains(mastodonVisibilities, v) {
			errs = errors.Join(errs, fmt.Errorf("step %d: Mastodon: Visibility %q is not one of %s", i+1, v, strings.Join(mastodonVisibilities, ", ")))
		}
	}
	return errs
}

var mastodonVisibilities = []string{"public", "unlisted", "private", "direct"}

// Discord's ways of showing a time: relative, short and long.
var timestampStyles = []string{"R", "f", "F"}

func isWebAddress(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// checkSettings reports settings with values the program cannot use. Unset
// ones are fine.
func checkSettings(s ACARSProcessorSettings) (errs error) {
	fail := func(format string, args ...any) {
		errs = errors.Join(errs, fmt.Errorf(format, args...))
	}
	if _, err := log.ParseLevel(s.LogLevel); err != nil && s.LogLevel != "" {
		fail("LogLevel %q is not one of trace, debug, info, warn, error, fatal, panic", s.LogLevel)
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil {
		fail("Timezone %q is not a time zone name such as America/New_York", s.Timezone)
	}
	switch s.Database.Type {
	case "", "sqlite":
	case "mariadb", "mysql":
		if s.Database.Enabled {
			if _, err := mariaDBDSN(s.Database.ConnectionString); err != nil {
				fail("Database: %w", err)
			}
		}
	default:
		fail("unknown database type %q, use sqlite or mariadb", s.Database.Type)
	}
	for _, number := range []struct {
		name       string
		value, max int
	}{
		{"MessageQueueSize", s.MessageQueueSize, math.MaxInt32},
		{"Database.RetentionDays", s.Database.RetentionDays, math.MaxInt32},
		{"ProfilingPort", s.ProfilingPort, 65535},
		{"ACARSHub.MaxConcurrentRequests", s.ACARSHub.MaxConcurrentRequests, math.MaxInt32},
		{"ACARSHub.ACARS.Port", s.ACARSHub.ACARS.Port, 65535},
		{"ACARSHub.VDLM2.Port", s.ACARSHub.VDLM2.Port, 65535},
	} {
		if number.value < 0 || number.value > number.max {
			fail("%s: %d is not from 0 to %d", number.name, number.value, number.max)
		}
	}
	return errs
}

// checkFilter reports built-in filter settings that cannot do what they say: a
// check that can never run, or that filters every message or none.
func checkFilter(b BuiltinFilter) (errs []error) {
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}
	if !reflect.DeepEqual(b, BuiltinFilter{}) && !slices.ContainsFunc(NonZeroFields(b), func(name string) bool {
		return name != "FilterOnFailure" && name != "Invert"
	}) {
		fail("the filter sets no check, only how checks behave")
	}
	for _, list := range []struct {
		name  string
		terms []string
	}{
		{"Labels", b.Labels},
		{"RequireAllTerms", b.RequireAllTerms},
		{"RequireAllRegexMatches", b.RequireAllRegexMatches},
	} {
		if list.terms != nil && len(list.terms) == 0 {
			fail("%s: the list is empty", list.name)
		}
	}
	for _, some := range []struct {
		name  string
		count int
		terms []string
	}{
		{"RequireTerms", b.RequireTerms.Count, b.RequireTerms.Terms},
		{"RequireRegexMatches", b.RequireRegexMatches.Count, b.RequireRegexMatches.Terms},
	} {
		switch {
		case some.count == 0 && some.terms == nil: // not used
		case len(some.terms) == 0:
			fail("%s: Terms is empty", some.name)
		case some.count < 1 || some.count > len(some.terms):
			fail("%s: Count is %d, it must be from 1 to %d, the number of Terms", some.name, some.count, len(some.terms))
		}
	}
	if similar := b.PreviousMessageSimilarity; !reflect.ValueOf(similar).IsZero() {
		if !(similar.Similarity > 0 && similar.Similarity <= 1) {
			fail("PreviousMessageSimilarity: Similarity is %g, it must be above 0 and at most 1", similar.Similarity)
		}
		if similar.MaximumLookBehind < 0 {
			fail("PreviousMessageSimilarity: MaximumLookBehind: %d is negative", similar.MaximumLookBehind)
		}
	}
	for _, number := range []struct {
		name  string
		value float64
	}{
		{"DictionaryPhraseLengthMinimum", float64(b.DictionaryPhraseLengthMinimum)},
		{"Frequency", b.Frequency},
		{"AboveDistanceNm", b.AboveDistanceNm},
		{"BelowDistanceNm", b.BelowDistanceNm},
		{"AboveDistanceMi", b.AboveDistanceMi},
		{"BelowDistanceMi", b.BelowDistanceMi},
		{"DuplicateWindowSeconds", float64(b.DuplicateWindowSeconds)},
		{"MaxAgeSeconds", float64(b.MaxAgeSeconds)},
	} {
		if number.value < 0 {
			fail("%s: %g is negative (0 turns it off)", number.name, number.value)
		}
	}
	return errs
}

// renameOldOptions moves options given by their old names to the new ones, so
// the filters only know the new names. checkKeys reports the old names.
func renameOldOptions(c *Config) (warnings []string) {
	for i := range c.Steps {
		b := &c.Steps[i].Filter.Builtin
		rename := func(oldName, newName string, oldValue, newValue **float64) {
			if *oldValue == nil {
				return
			}
			if *newValue == nil {
				*newValue = *oldValue
			} else {
				warnings = append(warnings, fmt.Sprintf("step %d: both %s and %s are set, using %s", i+1, oldName, newName, newName))
			}
			*oldValue = nil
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
	// Whether to colour the log. Unset colours it only when it goes to a terminal.
	ColorOutput *bool `json:",omitempty" default:"false"`
	// Database configuration
	Database ACARSProcessorDatabaseConfig `json:",omitempty"`
	// Time zone for ReceivedAtISO8601 and the formatTime template function, such as America/New_York. Unset means UTC.
	Timezone string `json:",omitempty" jsonschema:"example=America/New_York" default:"America/New_York"`
	// Set logging verbosity.
	LogLevel string `json:",omitempty" jsonschema:"default=info,enum=trace,enum=debug,enum=info,enum=warn,enum=warning,enum=error,enum=fatal,enum=panic" default:"info"`
	// Debugging only: a port to serve the Go profiler on, to this machine only (example: http://127.0.0.1:6060/debug/pprof/heap). 0 is off.
	ProfilingPort int `json:",omitempty" jsonschema:"default=0,minimum=0,maximum=65535" default:"0"`
	// How many messages to queue. If your steps take a long time, recommend no less than 1000. Works out to about 1KB memory used per message (this may become outdated).
	MessageQueueSize int `json:",omitempty" jsonschema:"default=1000,minimum=0" default:"1000"`
	// Whether to refrain from printing timestamps in logs.
	LogHideTimestamps bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// ACARSHub connection settings.
	ACARSHub ACARSHubConfig `jsonschema:"required"`
}

type ACARSProcessorDatabaseConfig struct {
	// Whether or not to use a database to save messages.
	Enabled bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Type of database to use
	Type string `json:"" jsonschema:"default=sqlite,enum=sqlite,enum=mariadb,enum=mysql" default:"sqlite"`
	// Connection string (if using an external database)
	ConnectionString string `json:",omitempty" jsonschema:"example=user:pass@tcp(127.0.0.1:3306)/dbname?charset=utf8mb4&parseTime=True&loc=Local" default:"user:pass@tcp(127.0.0.1:3306)/dbname?charset=utf8mb4&parseTime=True&loc=Local"`
	// How many days processed messages are kept. Unset or 0 keeps a database on disk for ever and one in memory for 1 day. Unprocessed messages, and the newest ones PreviousMessageSimilarity looks back at, are never deleted.
	RetentionDays int `json:",omitempty" jsonschema:"default=0,minimum=0" default:"0"`
	// Path to the database file (if using SQLITE). Unset or "" means ./messages.db; ":memory:" keeps the database in memory.
	SQLiteDatabasePath string `json:",omitempty" jsonschema:"default=./messages.db" default:"./messages.db"`
}

type ACARSHubConfig struct {
	// ACARS-specific settings when connecting to ACARSHub.
	ACARS ACARSConnectionConfig
	// VDLM2-specific settings when connecting to ACARSHub.
	VDLM2 VDLM2ConnectionConfig
	// Maximum number of requests from ACARSHub to process at once.
	MaxConcurrentRequests int `jsonschema:"default=1,minimum=0" default:"1"`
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
	Port int `jsonschema:"required,default=15550,minimum=0,maximum=65535" default:"15550"`
	// Only provide these fields to configured steps.
	SelectedFields []string
}

type VDLM2ConnectionConfig struct {
	Module `json:"-"`
	ACARSJSONConnection
	// VDLM2 JSON port.
	Port int `jsonschema:"required,default=15555,minimum=0,maximum=65535" default:"15555"`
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

// PublicPosting marks a receiver that anyone can read.
type PublicPosting struct {
	// Set when anyone can read what this receiver is sent, such as a public channel or account. The program then does not start unless AllowUnredactedPublic is set too.
	Public bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Accept that a Public receiver is sent messages as they were received, which can name people and carry what was never meant to be published.
	AllowUnredactedPublic bool `json:",omitempty" jsonschema:"default=false" default:"false"`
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
