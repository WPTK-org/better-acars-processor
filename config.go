package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net"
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

// config is the loaded config.
var config = Config{}

// The parts of the program that modules are in do not see the whole config, so
// what they need of its other steps is asked for here.
func init() {
	Settings = &config.ACARSProcessorSettings
	annotateSteps = func() (steps []AnnotateStep) {
		for _, step := range config.Steps {
			steps = append(steps, step.Annotate)
		}
		return steps
	}
	filterSteps = func() (steps []FilterStep) {
		for _, step := range config.Steps {
			steps = append(steps, step.Filter)
		}
		return steps
	}
	anyPublicReceiverConfigured = func() bool { return anyPublicReceiver(config) }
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
	for _, f := range feedsOf(s.ACARSHub) {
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
