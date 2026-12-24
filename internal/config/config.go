package config

import (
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

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	log "github.com/sirupsen/logrus"
	"gomodules.xyz/envsubst"
	"sigs.k8s.io/yaml"
)

// Active is the loaded config.
var Active = Config{}

// The parts of the program that modules are in do not see the whole config, so
// what they need of its other steps is asked for here.
func init() {
	core.Settings = &Active.ACARSProcessorSettings
	annotators.AnnotateSteps = func() (steps []annotators.AnnotateStep) {
		for _, step := range Active.Steps {
			steps = append(steps, step.Annotate)
		}
		return steps
	}
	filters.FilterSteps = func() (steps []filters.FilterStep) {
		for _, step := range Active.Steps {
			steps = append(steps, step.Filter)
		}
		return steps
	}
	annotators.AnyPublicReceiverConfigured = func() bool { return anyPublicReceiver(Active) }
}

// ExitConfig is the exit code for a config the program cannot use.
const ExitConfig = 78

// Options change what Parse does.
type Options struct {
	// Sandbox reads no secret file. Parse never logs or starts anything, so
	// that is all it leaves out.
	Sandbox bool
	// Name is the config as the messages call it, usually its path.
	Name string
	// HideEnvironment reads every variable that is set as the reference that
	// names it, so no value of the environment reaches a message.
	HideEnvironment bool
	// own is the program's own files, when they are worked out already.
	own *ownFiles
}

// Loaded is a config Parse has read and checked, with what goes with it.
// Nothing of it is shared with another Loaded or with the globals until Commit
// installs it.
type Loaded struct {
	Config  Config
	Regexes core.PrecompiledRegex
}

// MissingNotice is the notice ReadFile gives for a config that is not there and
// is to be taken as empty.
func MissingNotice(path string) string {
	return fmt.Sprintf("config file %q not found: starting with an empty config", path)
}

// ReadFile reads the config at path. A path that is not there is an error
// naming it, unless emptyIfMissing says to go on with no config, which the
// notice among the warnings says.
func ReadFile(path string, emptyIfMissing bool) (data []byte, warnings []string, err error) {
	// Said first, so that it is there when the old file cannot be read, such as
	// by the container's user.
	if workDir, err := os.Getwd(); err == nil {
		if notice := core.OldConfigNotice(path, workDir); notice != "" {
			warnings = append(warnings, notice)
		}
	}
	data, err = os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if emptyIfMissing {
			return nil, append(warnings, MissingNotice(path)), nil
		}
		return nil, warnings, fmt.Errorf("config file %q not found: give its path with -c, or make it from examples/config_example.yaml or as an empty file: %w", path, err)
	}
	return data, warnings, err
}

// LoadConfig reads the file at core.ConfigFilePath and makes it the config. It
// is only for tools and tests that still use it; the program uses Parse and Commit.
// The warnings are things to fix that do not stop the program; err lists
// everything that does. The config is made the active one either way, so that
// the log can follow its settings while the program says why it will not start.
func LoadConfig() (warnings []string, err error) {
	data, warnings, err := ReadFile(core.ConfigFilePath, false)
	if err != nil {
		return warnings, err
	}
	loaded, parseWarnings, err := Parse(data, filepath.Dir(core.ConfigFilePath), Options{Name: core.ConfigFilePath})
	install(loaded)
	return append(warnings, parseWarnings...), err
}

// install makes loaded the config, without the log settings.
func install(loaded Loaded) {
	Active = loaded.Config
	core.CompiledRegexes = loaded.Regexes
	core.ForgetTemplates()
	core.SetDialRules(Active.ACARSProcessorSettings)
}

// Commit makes loaded the config of the program: Active, the compiled
// expressions, the dial rules and the log settings. Nothing else may be using
// the old config.
func Commit(loaded Loaded) {
	install(loaded)
	core.ConfigureLogging()
}

// valueInError is a value of the config in an error of the decoder, which quotes
// one whose tag does not fit it.
var valueInError = regexp.MustCompile("(?s)`.*`")

// undecodedError is a Parse error that came before the config was read into
// its settings, so the Loaded holds none of them.
type undecodedError struct{ error }

func (e undecodedError) Unwrap() error { return e.error }

// Parse reads, checks and completes the config in data, without touching a
// global. Secrets given as files are read from dir, unless opts.Sandbox. The
// Loaded is as far as the reading got when err is set.
func Parse(data []byte, dir string, opts Options) (loaded Loaded, warnings []string, err error) {
	name := opts.Name
	if name == "" {
		name = "the config"
	}
	loaded.Regexes = core.PrecompiledRegex{}
	cfg := &loaded.Config
	if err := holdsNUL(data); err != nil {
		return loaded, nil, undecodedError{fmt.Errorf("unable to read %s: %w", name, err)}
	}

	// Replace environment variables, if present
	warnings = append(warnings, core.UnsetVariables(string(data))...)
	expand := envsubst.EvalEnv
	if opts.HideEnvironment {
		expand = func(text string) (string, error) { return envsubst.Eval(text, namedVariable) }
	}
	envEvalYaml, err := expand(string(data))
	if err != nil {
		return loaded, warnings, undecodedError{fmt.Errorf("unable to replace environment variables: %w", referenceError(string(data), err))}
	}

	// A value of the wrong kind is reported and left unset, and the rest is still
	// read, so the checks below can run.
	decode, keyWarnings, keyErr := CheckKeys([]byte(envEvalYaml))
	warnings = append(warnings, keyWarnings...)
	var undecoded undecodedError
	if !errors.As(keyErr, &undecoded) {
		if err := yaml.Unmarshal(decode, cfg); err != nil {
			undecoded = undecodedError{errors.Join(keyErr, errors.New(valueInError.ReplaceAllString(err.Error(), "a value")))}
		}
	}
	if undecoded.error != nil {
		return loaded, warnings, undecodedError{fmt.Errorf("unable to read %s: %w", name, undecoded.error)}
	}

	renamed, renameErr := renameOldOptions(cfg)
	warnings = append(append(warnings, renamed...), readHertz(cfg)...)
	resolvePaths(cfg, dir)
	// An own file is refused before any secret file is read, and is not read.
	ownSecrets := refuseOwnSecretFiles(cfg, dir, !opts.Sandbox, opts.own)
	var unreadable error
	if !opts.Sandbox {
		unreadable = readSecretFiles(cfg, dir)
	}
	// Every problem is reported, not only the first.
	invalid := errors.Join(keyErr, renameErr, unreadable, errors.Join(ownSecrets...), errors.Join(checkOwnFiles(cfg, dir, opts.own)...), CheckOptions(*cfg))
	if invalid != nil {
		invalid = fmt.Errorf("bad option in %s:\n%w", name, invalid)
	}
	ApplyDefaults(cfg)
	// With a value left out, what the config lacks cannot be told. With the
	// environment hidden, a number from a variable is always left out.
	var wrong *wrongKind
	if opts.HideEnvironment || !errors.As(keyErr, &wrong) {
		warnings = append(warnings, StepWarnings(*cfg)...)
	}

	for i := range cfg.Steps {
		cfg.Steps[i].Filter.InitMemory()
	}

	// Since the regexes will stay the same, compile them once rather than every time a regex step is called
	if err := compileRegexes(*cfg, loaded.Regexes); err != nil {
		invalid = errors.Join(invalid, fmt.Errorf("bad regex or expression in %s:\n%w", name, err))
	}
	return loaded, warnings, invalid
}

// referenceError is err, what the substitution says of text, with the line of the
// ${ it cannot read. What follows the ${ is not repeated: it can be of a password.
func referenceError(text string, err error) error {
	for at := 0; at < len(text); {
		switch {
		case strings.HasPrefix(text[at:], "$$"):
			at += 2
		case strings.HasPrefix(text[at:], "${"):
			// The reference ends at the first } that makes it whole: its default can hold
			// another one.
			end := at
			for whole := false; !whole; {
				next := strings.IndexByte(text[end:], '}')
				if next < 0 {
					return fmt.Errorf("line %d: a ${ is not followed by the name of a variable and a }: write ${NAME}, or $${ for a ${ that is text, also in a comment", editorLine(text, at))
				}
				end += next + 1
				_, bad := envsubst.Parse(text[at:end])
				whole = bad == nil
			}
			at = end
		default:
			at++
		}
	}
	return err
}

// namedVariable is what a variable stands for when the environment is hidden:
// the reference that names it, or nothing for one that is not set, which the
// warnings say already. A number from a variable reads as text then, so the
// check of a draft shows a line of this run only when the run with the
// environment says the same.
func namedVariable(name string) string {
	if _, set := os.LookupEnv(name); !set {
		return ""
	}
	return "${" + name + "}"
}

// CheckOptions reports options with values that make no sense.
func CheckOptions(c Config) (errs error) {
	s := c.ACARSProcessorSettings
	errs = errors.Join(CheckSettings(s), checkDigest(c))
	for i, step := range c.Steps {
		for _, err := range step.Filter.CheckStep() {
			errs = errors.Join(errs, fmt.Errorf("step %d: %w", i+1, err))
		}
	}
	errs = errors.Join(errs, checkAfterRedaction(c))
	for _, group := range c.moduleGroups() {
		for _, m := range group.modules {
			info := m.Info()
			problems := info.Problems
			for _, address := range info.Addresses {
				// The value is not repeated: it can hold a token.
				if address.Value != "" && !core.IsWebAddress(address.Value) {
					problems = append(problems, fmt.Errorf("%s: %s is not an http:// or https:// address", info.Block, address.Name))
				}
			}
			for _, tpl := range info.Templates {
				if _, err := core.ParseTemplate(m.Name(), tpl.Value); err != nil {
					problems = append(problems, fmt.Errorf("%s: %s: %w", info.Block, tpl.Name, err))
				}
			}
			if r, ok := m.(core.Receiver); ok {
				if r.UnredactedPublic() && (!group.redacted || !receivers.Redactable(r)) {
					problems = append(problems, fmt.Errorf("%s is Public and messages reach it as received: %s, or set AllowUnredactedPublic: true there to accept that", info.Block, receivers.HowToRedact(r, group.name)))
				}
				if _, err := r.DelayFor(); err != nil {
					problems = append(problems, fmt.Errorf("%s: Delay: %w", info.Block, err))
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
		return slices.ContainsFunc(step.Send.Modules(), func(r core.Receiver) bool { return r.Configured() && r.IsPublic() })
	})
}

// CheckSettings reports settings with values the program cannot use. Unset
// ones are fine.
func CheckSettings(s core.ACARSProcessorSettings) (errs error) {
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
	if err := core.CheckAllowedAddresses(s.AllowedPrivateAddresses); err != nil {
		errs = errors.Join(errs, err)
	}
	switch s.Database.Type {
	case "", "sqlite":
	case "mariadb", "mysql":
		if s.Database.Enabled {
			if _, err := core.MariaDBDSN(s.Database.ConnectionString); err != nil {
				fail("Database: %w", err)
			}
		}
	default:
		fail("unknown database type %q, use sqlite or mariadb", s.Database.Type)
	}
	if address := s.HTTPServer.Address; address != "" && !strings.EqualFold(address, "off") { //nolint:staticcheck // the deprecated key is read here to warn and still honour it
		_, port, err := net.SplitHostPort(address)
		if _, portErr := strconv.ParseUint(port, 10, 16); err != nil || portErr != nil {
			fail("HTTPServer.Address %q is not HOST:PORT such as 127.0.0.1:8080, or off", address)
		}
	}
	orZero := func(value *int) int {
		if value == nil {
			return 0
		}
		return *value
	}
	for _, number := range []struct {
		name       string
		value, max int
	}{
		{"MessageQueueSize", s.MessageQueueSize, 1_000_000},
		{"Database.RetentionDays", s.Database.RetentionDays, math.MaxInt32},
		{"Recording.KeepMegabytes", s.Recording.KeepMegabytes, 2000},
		{"ProfilingPort", s.ProfilingPort, 65535}, //nolint:staticcheck // the deprecated key is still range-checked
		{"LLM.MaxConcurrentCalls", s.LLM.MaxConcurrentCalls, 100},
		{"LLM.DailyRequestLimit", orZero(s.LLM.DailyRequestLimit), math.MaxInt32},
		{"LLM.DailyTokenLimit", orZero(s.LLM.DailyTokenLimit), math.MaxInt32},
		{"ACARSHub.Intake.WaitForLongestSeconds", s.ACARSHub.Intake.WaitForLongestSeconds, 60},
		{"ACARSHub.MaxConcurrentRequests", s.ACARSHub.MaxConcurrentRequests, 1000},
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
		if a.Host == "" && !a.Listens() {
			fail("%s.Host is needed to connect", setting)
		}
	}
	var listeners []core.Feed
	for _, f := range core.FeedsOf(s.ACARSHub) {
		if f.Listens() {
			ip, ok := core.ListenIP(f.Host)
			if !ok {
				fail("ACARSHub.%s.Host %q cannot be listened on: with Transport %s, leave it unset or use an IP address or localhost", f.Setting, f.Host, f.Transport)
			} else if f.Used() {
				// Every address includes each single one.
				for _, other := range listeners {
					taken, _ := core.ListenIP(other.Host)
					if f.Transport == other.Transport && f.Port == other.Port && (ip == taken || ip.IsUnspecified() || taken.IsUnspecified()) {
						fail("ACARSHub.%s listens on the same address and port as ACARSHub.%s", f.Setting, other.Setting)
					}
				}
				listeners = append(listeners, f)
			}
		}
		switch f.Transport {
		case "", core.TransportTCP:
		case core.TransportTCPListen, core.TransportUDPListen:
			// An additional connection needs its port whatever the transport.
			if f.Port == 0 && f.Tag == "" {
				fail("ACARSHub.%s.Port is needed with Transport %s", f.Setting, f.Transport)
			}
		default:
			fail("ACARSHub.%s.Transport %q is not one of tcp, tcp-listen, udp-listen", f.Setting, f.Transport)
		}
	}
	return errs
}

// renameOldOptions moves options given by their old names to the new ones, so
// the filters only know the new names. checkKeys reports the old names. An old
// name set against a new one that says the opposite is an error: neither can be
// the one to keep.
func renameOldOptions(c *Config) (warnings []string, err error) {
	for i := range c.Steps {
		for j, b := range c.Steps[i].Filter.Builtins() {
			rename := func(oldName, newName string, oldValue, newValue **float64) {
				if bothSet, _ := moveOption(oldValue, newValue); bothSet {
					warnings = append(warnings, fmt.Sprintf("step %d: both %s and %s are set, using %s", i+1, oldName, newName, newName))
				}
			}
			rename("AboveSignaldBm", "AboveSignaldB", &b.AboveSignaldBm, &b.AboveSignaldB) //nolint:staticcheck // reads the old name to replace it
			rename("BelowSignaldBm", "BelowSignaldB", &b.BelowSignaldBm, &b.BelowSignaldB) //nolint:staticcheck // reads the old name to replace it
			oldTower, groundStation := b.FromTower, b.FromGroundStation                    //nolint:staticcheck // reads the old name to replace it
			if _, differ := moveOption(&b.FromTower, &b.FromGroundStation); differ {       //nolint:staticcheck // reads the old name to replace it
				place := "Builtin"
				if j > 0 {
					place = "Unless"
				}
				err = errors.Join(err, fmt.Errorf("step %d: %s: FromTower is %t and FromGroundStation is %t: they are the same option, set only FromGroundStation", i+1, place, *oldTower, *groundStation))
			}
		}
	}
	return warnings, err
}

// readHertz turns every Frequency in Hz, the only form 2.0.3 could match, into MHz.
// One in kHz never matched a message, and is only warned of: a config that has it
// starts.
func readHertz(c *Config) (warnings []string) {
	number := func(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
	for i := range c.Steps {
		for j, b := range c.Steps[i].Filter.Builtins() {
			place := fmt.Sprintf("step %d: %s.Frequency: %s", i+1, []string{"Builtin", "Unless"}[j], number(b.Frequency))
			switch {
			case b.Frequency >= 1_000_000:
				b.Frequency /= 1e6
				warnings = append(warnings, fmt.Sprintf("%s is read as Hz: it is in MHz, write %s", place, number(b.Frequency)))
			case b.Frequency >= 10_000:
				warnings = append(warnings, fmt.Sprintf("%s matches no message: it is in MHz, write %s", place, number(b.Frequency/1000)))
			}
		}
	}
	return warnings
}

// moveOption copies an option set by its old name to the new one when the new
// one is not set, and clears the old one. bothSet says both were given; differ
// says they were given different values.
func moveOption[T comparable](oldValue, newValue **T) (bothSet, differ bool) {
	if *oldValue == nil {
		return false, false
	}
	if *newValue == nil {
		*newValue = *oldValue
	} else {
		bothSet, differ = true, **newValue != **oldValue
	}
	*oldValue = nil
	return bothSet, differ
}

// CompileRegexes compiles every regex the filter steps use into core.CompiledRegexes,
// and every expression into its filter, and reports each one that does not compile.
func CompileRegexes(c Config) error { return compileRegexes(c, core.CompiledRegexes) }

// compileRegexes does so into regexes.
func compileRegexes(c Config, regexes core.PrecompiledRegex) (errs error) {
	for i, step := range c.Steps {
		for _, pattern := range step.Redact.Patterns {
			exp, err := regexp.Compile(pattern)
			if err != nil {
				errs = errors.Join(errs, fmt.Errorf("step %d: Redact.Patterns: %q: %w", i+1, pattern, err))
				continue
			}
			regexes[pattern] = exp
		}
	}
	for i := range c.Steps {
		for _, builtin := range c.Steps[i].Filter.Builtins() {
			var fieldPatterns []string
			for _, c := range builtin.Fields {
				if c.Op == "regex" {
					fieldPatterns = append(fieldPatterns, c.Value)
				}
			}
			if err := builtin.CompileExpression(); err != nil {
				errs = errors.Join(errs, fmt.Errorf("step %d: Expression: %w", i+1, err))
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
					if regexes[term] != nil {
						continue
					}
					exp, err := regexp.Compile(term)
					if err != nil {
						errs = errors.Join(errs, fmt.Errorf("step %d: %s: %q: %w", i+1, option, term, err))
						continue
					}
					regexes[term] = exp
				}
			}
		}
	}
	return errs
}

// Main configuration for acars-processor. Have fun!
type Config struct {
	// These control acars-processor itself.
	ACARSProcessorSettings core.ACARSProcessorSettings
	// Actions to take on messages in the order they should be taken.
	Steps []ProcessingStep
	// A daily or weekly summary of what was received, sent to the receivers under its Send, which are set up as those of a step are.
	Digest DigestConfig `json:",omitempty"`
}

// Forwards tells whether a step passes on decoder lines, which are then saved
// with the messages.
func (c *Config) Forwards() bool {
	return slices.ContainsFunc(c.Steps, func(s ProcessingStep) bool { return s.Send.Forward.Configured() })
}

// moduleGroup is the modules of one step, or of the digest.
type moduleGroup struct {
	name    string
	modules []core.Module
	// The messages its receivers get have been redacted.
	redacted bool
}

// moduleGroups is every module the config can set, by where it is.
func (c *Config) moduleGroups() (groups []moduleGroup) {
	var redacted bool
	for i := range c.Steps {
		step := &c.Steps[i]
		redacted = step.redactedAfter(redacted)
		groups = append(groups, moduleGroup{fmt.Sprintf("step %d", i+1), step.Modules(), redacted})
	}
	digest := moduleGroup{name: "digest"}
	for _, m := range c.Digest.Send.Modules() {
		digest.modules = append(digest.modules, m)
	}
	return append(groups, digest)
}

type ProcessingStep struct {
	// Apply one or more filters in this step
	Filter filters.FilterStep `json:",omitempty"`
	// Add annotations from one or more annotators in this step
	Annotate annotators.AnnotateStep `json:",omitempty"`
	// Take out what could name a person or an aircraft before this and later steps send
	Redact receivers.RedactStep `json:",omitempty"`
	// Send the message to one or more receivers in this step
	Send receivers.ReceiverStep `json:",omitempty"`
}

// Modules is every module of the step.
func (s *ProcessingStep) Modules() (modules []core.Module) {
	for _, m := range s.Filter.Modules() {
		modules = append(modules, m)
	}
	for _, m := range s.Annotate.Modules() {
		modules = append(modules, m)
	}
	modules = append(modules, &s.Redact)
	for _, m := range s.Send.Modules() {
		modules = append(modules, m)
	}
	return modules
}
