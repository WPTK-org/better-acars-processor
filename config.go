package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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
	if config.ACARSProcessorSettings.LogFormat == "json" {
		log.SetFormatter(&log.JSONFormatter{DisableTimestamp: config.ACARSProcessorSettings.LogHideTimestamps})
	}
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
	// Said first, so that it is there when the old file cannot be read, such as
	// by the container's user.
	if workDir, err := os.Getwd(); err == nil {
		if notice := oldConfigNotice(configFilePath, workDir); notice != "" {
			warnings = append(warnings, notice)
		}
	}

	cb, err := os.ReadFile(configFilePath)
	if errors.Is(err, fs.ErrNotExist) {
		return warnings, fmt.Errorf("config file %q not found: copy config_example.yaml or pass -c: %w", configFilePath, err)
	}
	if err != nil {
		return warnings, err
	}

	// Replace environment variables, if present
	warnings = append(warnings, unsetVariables(string(cb))...)
	envEvalYaml, err := envsubst.EvalEnv(string(cb))
	if err != nil {
		return warnings, fmt.Errorf("unable to replace environment variables: %w", err)
	}

	decode, keyWarnings, keyErr := checkKeys([]byte(envEvalYaml))
	warnings = append(warnings, keyWarnings...)

	// Marshal the YAML config into the config struct. A value of the wrong type
	// is left unset and the rest is still read, so the checks below can run.
	var wrongType *json.UnmarshalTypeError
	decodeErr := yaml.Unmarshal(decode, &config)
	if decodeErr != nil {
		decodeErr = fmt.Errorf("unable to read %s: %w", configFilePath, decodeErr)
		if !errors.As(decodeErr, &wrongType) {
			return warnings, errors.Join(keyErr, decodeErr)
		}
	}

	warnings = append(warnings, renameOldOptions(&config)...)
	unreadable := readSecretFiles(&config, filepath.Dir(configFilePath))
	// Every problem is reported, not only the first.
	invalid := errors.Join(keyErr, unreadable, checkOptions(config))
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
		if g := &config.Steps[i].Filter.Geofence; g.Configured() {
			g.memory = newZoneMemory()
		}
		if cooldown := &config.Steps[i].Filter.Cooldown; cooldown.Configured() {
			cooldown.memory = newCooldownMemory()
		}
	}

	// Since the regexes will stay the same, compile them once rather than every time a regex step is called
	if err := compileRegexes(config); err != nil {
		invalid = errors.Join(invalid, fmt.Errorf("bad regex or expression in %s:\n%w", configFilePath, err))
	}
	return warnings, errors.Join(decodeErr, invalid)
}

// checkOptions reports options with values that make no sense.
func checkOptions(c Config) (errs error) {
	s := c.ACARSProcessorSettings
	errs = errors.Join(checkSettings(s), checkDigest(c))
	for i, step := range c.Steps {
		for _, err := range step.Filter.checkStep() {
			errs = errors.Join(errs, fmt.Errorf("step %d: %w", i+1, err))
		}
	}
	errs = errors.Join(errs, checkAfterRedaction(c))
	for _, group := range c.moduleGroups() {
		for _, m := range group.modules {
			info := m.info()
			problems := info.problems
			for _, address := range info.addresses {
				// The value is not repeated: it can hold a token.
				if address.value != "" && !isWebAddress(address.value) {
					problems = append(problems, fmt.Errorf("%s: %s is not an http:// or https:// address", info.block, address.name))
				}
			}
			for _, tpl := range info.templates {
				if _, err := parseTemplate(m.Name(), tpl.value); err != nil {
					problems = append(problems, fmt.Errorf("%s: %s: %w", info.block, tpl.name, err))
				}
			}
			if r, ok := m.(Receiver); ok {
				if r.unredactedPublic() && (!group.redacted || !redactable(r)) {
					problems = append(problems, fmt.Errorf("%s is Public and messages reach it as received: %s, or set AllowUnredactedPublic: true there to accept that", info.block, howToRedact(r, group.name)))
				}
				if _, err := r.delay(); err != nil {
					problems = append(problems, fmt.Errorf("%s: Delay: %w", info.block, err))
				}
			}
			for _, err := range problems {
				errs = errors.Join(errs, fmt.Errorf("%s: %w", group.name, err))
			}
		}
	}
	return errs
}

// anyPublicReceiver tells whether a step sends to a receiver anyone can read.
func anyPublicReceiver(c Config) bool {
	return slices.ContainsFunc(c.Steps, func(step ProcessingStep) bool {
		return slices.ContainsFunc(step.Send.modules(), func(r Receiver) bool { return r.Configured() && r.isPublic() })
	})
}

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
	if f := s.LogFormat; f != "" && f != "text" && f != "json" {
		fail("LogFormat %q is not text or json", f)
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil {
		fail("Timezone %q is not a time zone name such as America/New_York", s.Timezone)
	}
	if err := checkAllowedAddresses(s.AllowedPrivateAddresses); err != nil {
		errs = errors.Join(errs, err)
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
	if address := s.HTTPServer.Address; address != "" {
		_, port, err := net.SplitHostPort(address)
		if _, portErr := strconv.ParseUint(port, 10, 16); err != nil || portErr != nil {
			fail("HTTPServer.Address %q is not HOST:PORT such as 127.0.0.1:8080", address)
		}
	}
	if s.HTTPServer.Tracks && s.HTTPServer.Address == "" {
		fail("HTTPServer.Tracks needs HTTPServer.Address")
	}
	for _, number := range []struct {
		name       string
		value, max int
	}{
		{"MessageQueueSize", s.MessageQueueSize, math.MaxInt32},
		{"Database.RetentionDays", s.Database.RetentionDays, math.MaxInt32},
		{"ProfilingPort", s.ProfilingPort, 65535},
		{"LLM.MaxConcurrentCalls", s.LLM.MaxConcurrentCalls, 100},
		{"LLM.DailyRequestLimit", s.LLM.DailyRequestLimit, math.MaxInt32},
		{"LLM.DailyTokenLimit", s.LLM.DailyTokenLimit, math.MaxInt32},
		{"ACARSHub.Intake.WaitForLongestSeconds", s.ACARSHub.Intake.WaitForLongestSeconds, 60},
		{"ACARSHub.MaxConcurrentRequests", s.ACARSHub.MaxConcurrentRequests, math.MaxInt32},
		{"ACARSHub.ACARS.Port", s.ACARSHub.ACARS.Port, 65535},
		{"ACARSHub.VDLM2.Port", s.ACARSHub.VDLM2.Port, 65535},
	} {
		if number.value < 0 || number.value > number.max {
			fail("%s: %d is not from 0 to %d", number.name, number.value, number.max)
		}
	}
	// Health and counters are kept under a feed's name, so each needs its own.
	tags := map[string]bool{"acars": true, "vdlm2": true}
	for i, a := range s.ACARSHub.Additional {
		setting := fmt.Sprintf("ACARSHub.Additional[%d]", i)
		if a.Tag == "" {
			fail("%s.Tag is needed", setting)
		} else if tags[strings.ToLower(a.Tag)] {
			fail("%s.Tag %q is already in use: give each connection its own, other than acars and vdlm2", setting, a.Tag)
		}
		tags[strings.ToLower(a.Tag)] = true
		if a.Port < 1 || a.Port > 65535 {
			fail("%s.Port: %d is not from 1 to 65535", setting, a.Port)
		}
		if a.Host == "" && !a.listens() {
			fail("%s.Host is needed to connect", setting)
		}
	}
	var listeners []feed
	for _, f := range s.ACARSHub.feeds() {
		if f.listens() {
			ip, ok := listenIP(f.Host)
			if !ok {
				fail("ACARSHub.%s.Host %q cannot be listened on: with Transport %s, leave it unset or use an IP address or localhost", f.setting, f.Host, f.Transport)
			} else if f.used() {
				// Every address includes each single one.
				for _, other := range listeners {
					taken, _ := listenIP(other.Host)
					if f.Transport == other.Transport && f.port == other.port && (ip == taken || ip.IsUnspecified() || taken.IsUnspecified()) {
						fail("ACARSHub.%s listens on the same address and port as ACARSHub.%s", f.setting, other.setting)
					}
				}
				listeners = append(listeners, f)
			}
		}
		switch f.Transport {
		case "", transportTCP:
		case transportTCPListen, transportUDPListen:
			// An additional connection needs its port whatever the transport.
			if f.port == 0 && f.tag == "" {
				fail("ACARSHub.%s.Port is needed with Transport %s", f.setting, f.Transport)
			}
		default:
			fail("ACARSHub.%s.Transport %q is not one of tcp, tcp-listen, udp-listen", f.setting, f.Transport)
		}
	}
	return errs
}

// renameOldOptions moves options given by their old names to the new ones, so
// the filters only know the new names. checkKeys reports the old names.
func renameOldOptions(c *Config) (warnings []string) {
	for i := range c.Steps {
		for _, b := range c.Steps[i].Filter.builtins() {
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
	}
	return warnings
}

// compileRegexes compiles every regex and expression the filter steps use and
// reports each one that does not compile.
func compileRegexes(c Config) (errs error) {
	for i, step := range c.Steps {
		for _, pattern := range step.Redact.Patterns {
			exp, err := regexp.Compile(pattern)
			if err != nil {
				errs = errors.Join(errs, fmt.Errorf("step %d: Redact.Patterns: %q: %w", i+1, pattern, err))
				continue
			}
			CompiledRegexes[pattern] = exp
		}
	}
	for i := range c.Steps {
		for _, builtin := range c.Steps[i].Filter.builtins() {
			var fieldPatterns []string
			for _, c := range builtin.Fields {
				if c.Op == "regex" {
					fieldPatterns = append(fieldPatterns, c.Value)
				}
			}
			if builtin.Expression != "" {
				if _, err := compileExpression(builtin.Expression); err != nil {
					errs = errors.Join(errs, fmt.Errorf("step %d: Expression: %w", i+1, err))
				}
			}
			var wordPatterns []string
			for _, a := range builtin.WordAlerts {
				wordPatterns = append(wordPatterns, a.Regexes...)
			}
			for option, terms := range map[string][]string{
				"WordAlerts":             wordPatterns,
				"Fields":                 fieldPatterns,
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
	// A daily or weekly summary of what was received, sent to the receivers under its Send, which are set up as those of a step are.
	Digest DigestConfig `json:",omitempty"`
}

// forwards tells whether a step passes on decoder lines, which are then saved
// with the messages.
func (c *Config) forwards() bool {
	return slices.ContainsFunc(c.Steps, func(s ProcessingStep) bool { return s.Send.Forward.Configured() })
}

// moduleGroup is the modules of one step, or of the digest.
type moduleGroup struct {
	name    string
	modules []Module
	// The messages its receivers get have been redacted.
	redacted bool
}

// moduleGroups is every module the config can set, by where it is.
func (c *Config) moduleGroups() (groups []moduleGroup) {
	var redacted bool
	for i := range c.Steps {
		step := &c.Steps[i]
		redacted = step.redactedAfter(redacted)
		groups = append(groups, moduleGroup{fmt.Sprintf("step %d", i+1), step.modules(), redacted})
	}
	digest := moduleGroup{name: "digest"}
	for _, m := range c.Digest.Send.modules() {
		digest.modules = append(digest.modules, m)
	}
	return append(groups, digest)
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
	// How many messages to queue. Unset means 1000, and if your steps take a long time, use no less. Works out to about 1KB memory used per message (this may become outdated).
	MessageQueueSize int `json:",omitempty" jsonschema:"default=1000,minimum=0" default:"1000"`
	// A kill switch for public posts: while a file exists at this path, nothing is sent to any receiver marked Public. Create it to stop posting and delete it to go on. Messages skipped meanwhile are not sent later. A relative path starts at the config file's folder.
	PublicKillSwitchFile string `json:",omitempty" jsonschema:"example=./stop-public-posts" default:"./stop-public-posts"`
	// The folder where reference data that is downloaded is kept, such as the aircraft database. A relative path starts at the config file's folder, so in the container it is on the data volume. Unset means reference-data.
	ReferenceDataDirectory string `json:",omitempty" jsonschema:"default=reference-data" default:"reference-data"`
	// How log lines are written: text, or json with one object per line and never any colour.
	LogFormat string `json:",omitempty" jsonschema:"default=text,enum=text,enum=json" default:"text"`
	// Whether to refrain from printing timestamps in logs.
	LogHideTimestamps bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Daily limits of the LLM filter and annotator.
	LLM LLMSettings `json:",omitempty"`
	// Health check, metrics and recent messages over HTTP.
	HTTPServer HTTPServerConfig `json:",omitempty"`
	// Refuse HTTP calls to private, loopback and link-local addresses, except those in AllowedPrivateAddresses. Off by default, so webhooks and tar1090 on your own network work.
	BlockPrivateAddresses bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Host names, IP addresses or ranges (192.168.1.0/24) that may be called when BlockPrivateAddresses is on.
	AllowedPrivateAddresses []string `json:",omitempty"`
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
	// More connections carrying ACARS-format JSON, such as Inmarsat L-band (IMSL) and Iridium (IRDM) from acars_router. Their messages are handled as ACARS ones, with ACARS.SelectedFields.
	Additional []AdditionalConnectionConfig `json:",omitempty"`
	// Maximum number of requests from ACARSHub to process at once. Unset means 1.
	MaxConcurrentRequests int `jsonschema:"default=1,minimum=0" default:"1"`
	// Which messages are kept when they are received.
	Intake IntakeConfig
}

type ACARSJSONConnection struct {
	// With Transport tcp, the IP or DNS name serving JSON on Port. With a listen transport, the local address to listen on, where unset means every address.
	Host string `json:",omitempty" jsonschema:"default=acars_router" default:"acars_router"`
	// How messages arrive. tcp connects to Host and Port. tcp-listen and udp-listen wait on Port for a decoder or router to send to this program; anyone who can reach the port can send messages.
	Transport string `json:",omitempty" jsonschema:"default=tcp,enum=tcp,enum=tcp-listen,enum=udp-listen" default:"tcp"`
}

// AdditionalConnectionConfig is one more source of ACARS-format JSON.
type AdditionalConnectionConfig struct {
	// Put in ACARSProcessor.SourceTag on every message from this connection, to tell the sources apart.
	Tag string `jsonschema:"required,example=IMSL,example=IRDM" default:"IMSL"`
	ACARSJSONConnection
	// JSON port, as for ACARS. acars_router serves IMSL on 15557 and IRDM on 15558.
	Port int `jsonschema:"required,minimum=0,maximum=65535" default:"15557"`
}

type ACARSConnectionConfig struct {
	ACARSJSONConnection
	// ACARS JSON port. With tcp, acars_router serves ACARS on 15550 (and Inmarsat L-band on 15557, Iridium on 15558). With a listen transport, the port to send to, such as 5550. ACARS Hub v4 serves no JSON port: use acars_router.
	Port int `jsonschema:"required,default=15550,minimum=0,maximum=65535" default:"15550"`
	// Only provide these fields to configured steps.
	SelectedFields []string
}

type VDLM2ConnectionConfig struct {
	ACARSJSONConnection
	// VDLM2 JSON port. With tcp, acars_router serves VDLM2 on 15555. With a listen transport, the port to send to, such as 5555. ACARS Hub v4 serves no JSON port: use acars_router.
	Port int `jsonschema:"required,default=15555,minimum=0,maximum=65535" default:"15555"`
	// Only provide these fields to configured steps.
	SelectedFields []string
}

// A module is one part of a step: a filter, an annotator or a receiver. Each
// kind has one list of its modules, the modules method of its step type.
type Module interface {
	// How the module should be named in logs and elsewhere
	Name() string
	// Returns whether or not the module is configured for a given step.
	Configured() bool
	// What loading the config checks about the module.
	info() moduleInfo
}

// moduleInfo describes a module's block in a step.
type moduleInfo struct {
	// The block's name in its step, such as Discord.
	block string
	// The settings without which the module is off.
	required []string
	// Settings that must be http:// or https:// addresses, if set.
	addresses []textSetting
	// Settings that are templates of message fields.
	templates []templateSetting
	// Settings that name message fields.
	fields []fieldSetting
	// Whatever else cannot work.
	problems []error
}

type textSetting struct{ name, value string }

type templateSetting struct {
	textSetting
	// The template writes JSON.
	json bool
}

type fieldSetting struct {
	name   string
	fields []string
}

// An Annotator provides annotations to received messages. Annotations here just
// means additional fields and values.
type Annotator interface {
	Module
	// Annotate keeps in the store what it needs for the next message.
	Annotate(*store, APMessage) (APMessage, error)
	// Every field the annotator can add.
	GetDefaultFields() []string
	// Empty values of what the annotator reads.
	samples() []any
}

// Filterers evaluate fields provided by previous steps they are compatible
// with (like "ACARSMessage.AircraftGeolocation"). If the message is not
// filtered, it proceeds to the next step.
type Filterer interface {
	Module
	// The main entrypoint into a Filterer, returns true if the message
	// should be filtered. It keeps in the store what it needs for the next.
	Filter(*store, APMessage) (filter bool, reason string, err error)
}

// Receivers are destinations where annotated and filtered messages are sent.
// An example is a webhook.
type Receiver interface {
	Module
	// Send sends a message, keeping in the store what it needs for the next.
	// postID names what was posted, for a Deleter, and may be empty.
	Send(*store, Delivery) (postID string, err error)
	// Provided by embedding PublicPosting.
	unredactedPublic() bool
	isPublic() bool
	// Provided by embedding PublicationDelay.
	delay() (time.Duration, error)
}

// Delivery is one message on its way to the receivers of a step.
type Delivery struct {
	Message APMessage
	// The line the message came from, as received. A message read back from
	// the database has it only if it was saved with a Forward receiver
	// configured.
	Raw []byte
	// The number of the step that sends it, from 1, or digestStep.
	Step int
	// Tells this message from every other one, the same after it is read back
	// from the database. "" for a message that does not come from a source.
	ID string
	// Set when the kill switch keeps the message from a public receiver. nil
	// when nothing asks.
	skipped *bool
	// Closed to end the waits of a delayed send. nil for any other.
	stop <-chan struct{}
	// Message was redacted and has had nothing added since.
	redacted bool
	// A step redacted it, so there is nothing to look the aircraft up by.
	anonymised bool
}

// A Deleter is a receiver that can take down what it posted.
type Deleter interface {
	Delete(s *store, postID string) error
}

type ProcessingStep struct {
	// Apply one or more filters in this step
	Filter FilterStep `json:",omitempty"`
	// Add annotations from one or more annotators in this step
	Annotate AnnotateStep `json:",omitempty"`
	// Take out what could name a person or an aircraft before this and later steps send
	Redact RedactStep `json:",omitempty"`
	// Send the message to one or more receivers in this step
	Send ReceiverStep `json:",omitempty"`
}

type FilterStep struct {
	// Built-in filters
	Builtin BuiltinFilter
	// Pass messages by where their aircraft is. It runs after Builtin and before LLM and Cooldown.
	Geofence GeofenceFilter `json:",omitempty"`
	// Ask a language model whether a message matches what you describe. It runs after the built-in filters. It drops a message with no text without asking, unless Shadow is set.
	LLM LLMFilter
	// Let only so many messages of one aircraft, flight or station through in a time.
	Cooldown CooldownFilter `json:",omitempty"`
	// Keep a message Builtin would drop if it passes every option here. An option that cannot be checked does not keep it. Cooldown still applies to what is kept.
	Unless *BuiltinFilter `json:",omitempty"`
	// When the step's filters keep a message with every option checked, do not run the filters of later steps on it. Their SelectedFields still apply.
	SkipRemainingFilters bool `json:",omitempty" default:"false"`
	// Remove all but these fields for this filter step. You can have a filter step that only selects fields.
	SelectedFields []string
}

type AnnotateStep struct {
	// Look up geolocation, including distance from a reference point to aircraft, from a tar1090 instance (which can be self-hosted)
	Tar1090 Tar1090Annotator
	// 	// Look up geolocation, including distance from a reference point to aircraft, from ADSB-Exchange
	ADSB ADSBExchangeAnnotator
	// Look up the aircraft in your tar1090 and in free ADS-B services, in the order you list them.
	ADSBProviders ADSBProvidersAnnotator
	// Name the airline of a flight number and give the number in both forms.
	Airline AirlineAnnotator
	// Look up the aircraft and its flight's route at adsbdb.com.
	ADSBdb ADSBdbAnnotator
	// Look up the aircraft's type, airline, route and CPDLC instruction at Airframes.
	Airframes AirframesAnnotator
	// Look up the aircraft in the downloaded tar1090-db database.
	AircraftDB AircraftDBAnnotator
	// Look up US aircraft in the downloaded FAA aircraft registry.
	FAA FAAAnnotator
	// Name the airports the message text mentions.
	Airports AirportsAnnotator
	// Add the weather at the destination.
	Weather WeatherAnnotator
	// Name the ground station a VDL2 message was sent to, from your file.
	GroundStation GroundStationAnnotator
	// Say what a message's label is for.
	Label LabelAnnotator `json:",omitempty"`
	// Mark aircraft that are in a list such as plane-alert-db.
	Watchlist WatchlistAnnotator `json:",omitempty"`
	// Ask a language model to explain, translate, extract from or score the message. It runs after the other annotators.
	LLM LLMAnnotator
}

// PublicPosting marks a receiver that anyone can read.
type PublicPosting struct {
	// Set when anyone can read what this receiver is sent, such as a public channel or account. The program then does not start unless AllowUnredactedPublic is set too.
	Public bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Accept that a Public receiver is sent messages as they were received, which can name people and carry what was never meant to be published.
	AllowUnredactedPublic bool `json:",omitempty" jsonschema:"default=false" default:"false"`
}

// modules is every module of the step.
func (s *ProcessingStep) modules() (modules []Module) {
	for _, m := range s.Filter.modules() {
		modules = append(modules, m)
	}
	for _, m := range s.Annotate.modules() {
		modules = append(modules, m)
	}
	modules = append(modules, &s.Redact)
	for _, m := range s.Send.modules() {
		modules = append(modules, m)
	}
	return modules
}

func (p PublicPosting) isPublic() bool { return p.Public }

// pointlessAllow tells whether unredacted posting is accepted for a receiver
// that is not marked Public.
func (p PublicPosting) pointlessAllow() bool { return p.AllowUnredactedPublic && !p.Public }

// unredactedPublic tells whether the receiver is public without the user having
// accepted that messages are sent as received.
func (p PublicPosting) unredactedPublic() bool {
	return p.Public && !p.AllowUnredactedPublic
}

type ReceiverStep struct {
	// Send messages through an Apprise API server, which can notify many services.
	Apprise AppriseReceiver
	// Post messages on Bluesky.
	Bluesky BlueskyReceiver
	// Send messages to a Discord channel using a webhook created from that channel.
	Discord DiscordReceiver
	// Pass each message on, as the decoder wrote it, over TCP or UDP.
	Forward ForwardReceiver
	// Append messages to a JSON Lines file.
	JSONLines JSONLinesReceiver
	// Post messages in a Matrix room.
	Matrix MatrixReceiver
	// Publish messages to an MQTT broker, and announce them to Home Assistant.
	MQTT MQTTReceiver
	// Create posts with messages using Mastodon.
	Mastodon MastodonReceiver
	// Send messages to NewRelic as a custom event type.
	NewRelic NewRelicReceiver
	// Post messages in a Telegram chat through a bot.
	Telegram TelegramReceiver
	// Generic webhook receiver. Please read README for how to use custom payloads.
	Webhook WebHookReceiver
}

type PrecompiledRegex map[string]*regexp.Regexp
