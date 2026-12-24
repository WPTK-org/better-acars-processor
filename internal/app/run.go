package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// What the build set, passed in by main.
var BuildVersion, BuildCommit, BuildDate = "dev", "unknown", "unknown"

// LogFilePath is the -log flag.
var LogFilePath string

// RunProgram runs the program until a signal or the end of parent, and returns the
// exit code.
func RunProgram(parent context.Context, interactive bool, replayFile string) int {
	if LogFilePath != "" {
		file, err := openLogFile(LogFilePath)
		if err != nil {
			log.Error(core.Attention("unable to open the log file: %v", err))
			return 1
		}
		defer func() { _ = file.Close() }()
		log.SetOutput(file)
		// A crash is written there too, as a service has nowhere else.
		if err := debug.SetCrashOutput(file, debug.CrashOptions{}); err != nil {
			log.Warn(core.Attention("crashes will not be logged: %v", err))
		}
	}
	if abs, err := filepath.Abs(core.ConfigFilePath); err == nil {
		// Relative to where the program was started, whatever it does later.
		core.ConfigFilePath = abs
	}
	// A replay starts no server, so no address of one can fail it.
	listen := ListenOff
	if replayFile == "" {
		var err error
		if listen, err = ResolveListen(ListenFlag, os.Getenv(ListenEnv), ""); err != nil {
			log.Error(core.Attention("%s", err))
			return config.ExitConfig
		}
	}
	// A missing file is an empty config, for the web interface to fill in,
	// but only where there is a web interface. One that -c names is a mistake in
	// the name: the variable, as in examples/docker-compose.yml, can name the file
	// that a first start is to make.
	emptyIfMissing := replayFile == "" && listen != ListenOff && !flagGiven("c")
	dir := filepath.Dir(core.ConfigFilePath)
	data, notices, readErr := config.ReadFile(core.ConfigFilePath, emptyIfMissing)
	loaded := config.Loaded{Regexes: core.PrecompiledRegex{}}
	var warnings []string
	parseErr := readErr
	if readErr == nil {
		loaded, warnings, parseErr = config.Parse(data, dir, config.Options{Name: core.ConfigFilePath})
	}
	if replayFile != "" {
		return replay(loaded, append(notices, warnings...), parseErr, replayFile)
	}
	if errors.Is(readErr, fs.ErrNotExist) {
		for _, notice := range notices {
			log.Warn(core.Attention("%s", notice))
		}
		log.Error(core.Attention("%s", readErr))
		return config.ExitConfig
	}
	// What is set in the file only fills in for the flags and variables. A file
	// that cannot be used still says where its server is to answer, so that the
	// page which says what is wrong can be reached.
	fileListen, fileProfilePort := loaded.Config.ACARSProcessorSettings.HTTPServer.Address, loaded.Config.ACARSProcessorSettings.ProfilingPort //nolint:staticcheck // the deprecated keys still work
	if parseErr != nil {
		fileListen, fileProfilePort = startOnlyKeys(data)
	}
	listen, err := ResolveListen(ListenFlag, os.Getenv(ListenEnv), fileListen)
	if err != nil {
		log.Error(core.Attention("%s", err))
		return config.ExitConfig
	}
	profilePort, asked, err := ResolveProfilePort(ProfilePortFlag, os.Getenv(ProfilePortEnv), fileProfilePort)
	if err != nil {
		log.Error(core.Attention("%s", err))
		return config.ExitConfig
	}
	// Only the flag and the variable (asked) may stop the start over their port.
	host := NewHost(HostOptions{Listen: listen, ProfilePort: profilePort, ProfilePortRequired: asked, Interactive: interactive, FileListen: fileListen, FileProfilePort: fileProfilePort})
	// Before Serve, which may have started the profiler when the bind fails.
	defer host.Close()
	if err := host.Serve(); err != nil {
		if !core.DryRun {
			log.Error(core.Attention("%s", err))
			return 1
		}
		// Most likely the running program has the address.
		log.Warn(core.Attention("dry run without the HTTP server: %v", err))
	}
	// Cancelled on the first signal from the OS, which stops the intake.
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	// What a job's run lasts for, whether or not the first start succeeds.
	host.jobs.setParent(ctx)
	// After the first signal the OS default applies again, so a second one ends
	// the program even while the start is still blocked.
	go func() {
		<-ctx.Done()
		stop()
	}()
	err = Run(ctx, func() (func(), error) {
		var err error
		if readErr != nil {
			for _, notice := range notices {
				log.Warn(core.Attention("%s", notice))
			}
			log.Error(core.Attention("%s", readErr))
			host.Fail(core.ConfigFilePath, notices, readErr)
			err = configError{readErr}
		} else {
			err = host.Start(ctx, data, dir, core.ConfigFilePath, notices...)
		}
		// With a server to say why, the program stays up for the person to fix it.
		if err != nil && host.Addr() == "" {
			return nil, err
		}
		return host.Stop, nil
	})
	if err != nil {
		return ExitCode(err)
	}
	return 0
}

// replay runs the lines of file through the config, which is loaded as far as
// err says, and returns the exit code.
func replay(loaded config.Loaded, notices []string, err error, file string) int {
	adjustLoaded(&loaded, false)
	config.Commit(loaded)
	// A quiet LogLevel must not hide why the program will not start.
	if err != nil {
		log.SetLevel(max(log.GetLevel(), log.WarnLevel))
	}
	for _, notice := range notices {
		log.Warn(core.Attention("%s", notice))
	}
	if err != nil {
		log.Error(core.Attention("%s", err))
		return config.ExitConfig
	}
	// Only the totals: the log for each message would bury them. LogPrompts asks
	// for that log.
	if !core.DryRun || !core.Settings.LLM.LogPrompts {
		log.SetLevel(min(log.GetLevel(), log.WarnLevel))
	}
	return Replay(file, os.Stdout)
}

// CheckConfig reads the config file, prints what is wrong with it and returns
// the exit code.
func CheckConfig(out io.Writer) int {
	data, warnings, err := config.ReadFile(core.ConfigFilePath, false)
	if err != nil {
		lines, exit := checkLines(warnings, err, core.ConfigFilePath)
		printLines(out, lines)
		return exit
	}
	lines, exit := CheckBytes(data, filepath.Dir(core.ConfigFilePath), core.ConfigFilePath)
	// The notice about an old config path comes before the rest.
	printLines(out, append(prefixed("warning: ", warnings), lines...))
	return exit
}

// CheckBytes checks a config as the program would load it, without changing
// anything of the program, and returns what -check prints, line by line, and
// the exit code (config.ExitConfig when it cannot be used). name is what the
// lines call the config, usually its path.
func CheckBytes(data []byte, dir, name string) (lines []string, exit int) {
	return checkBytes(data, dir, config.Options{Name: name})
}

// CheckDraftBytes is CheckBytes for a config a session wrote, which is shown to
// the session. The verdict is that of the check as the program loads the config,
// with the environment as it is. The words are only those that the check says
// the same without the environment (every variable that is set is read as the
// reference that names it), so no value of the environment is in a line. When the
// check with the environment says something that the other does not, one line
// says that a value read from the environment or a file was refused or warned of,
// and names the settings that read one.
func CheckDraftBytes(data []byte, dir, name string) (lines []string, exit int) {
	real, exit := checkBytes(data, dir, config.Options{Name: name})
	// Text that is not YAML once its variables are replaced fails every step of
	// the check with the same cause: it is said once, in plain words. The verdict
	// is the real check's; only its words change.
	if exit != 0 {
		if problem := config.SyntaxProblem(data, name); problem != "" {
			return []string{"error: " + problem}, exit
		}
	}
	hidden, _ := checkBytes(data, dir, config.Options{Name: name, HideEnvironment: true})
	same := map[string]int{}
	for _, line := range hidden {
		same[line]++
	}
	usable := name + " can be used"
	var refused, warned bool
	for _, line := range real {
		switch {
		case line == usable:
			lines = append(lines, line)
		case same[line] > 0:
			same[line]--
			lines = append(lines, line)
		case strings.HasPrefix(line, "error: "):
			refused = true
		default:
			warned = true
		}
	}
	if !refused && !warned {
		return lines, exit
	}
	settings := config.ReferenceSettings(data)
	const most = 20
	list := "none that can be named"
	if len(settings) > 0 {
		if len(settings) > most {
			settings = append(settings[:most:most], fmt.Sprintf("and %d more", len(settings)-most))
		}
		list = strings.Join(settings, ", ")
	}
	if refused {
		lines = append(lines, "error: A value read from the environment or a file was refused. Settings that use one: "+list+".")
	}
	if warned {
		lines = append(lines, "warning: A value read from the environment or a file gave a warning. Settings that use one: "+list+".")
	}
	return lines, exit
}

func checkBytes(data []byte, dir string, opts config.Options) (lines []string, exit int) {
	_, warnings, err := config.Parse(data, dir, opts)
	return checkLines(warnings, err, opts.Name)
}

func checkLines(warnings []string, err error, name string) (lines []string, exit int) {
	lines = prefixed("warning: ", warnings)
	if err != nil {
		for _, line := range strings.Split(err.Error(), "\n") {
			lines = append(lines, "error: "+line)
		}
		return lines, config.ExitConfig
	}
	return append(lines, name+" can be used"), 0
}

func prefixed(prefix string, texts []string) (lines []string) {
	for _, text := range texts {
		lines = append(lines, prefix+text)
	}
	return lines
}

func printLines(out io.Writer, lines []string) {
	for _, line := range lines {
		_, _ = fmt.Fprintln(out, line)
	}
}

// RunTakedown loads the config, deletes the post ref names and returns the exit
// code.
func RunTakedown(out io.Writer, ref string) int {
	if _, err := config.LoadConfig(); err != nil {
		_, _ = fmt.Fprintln(out, "error:", err)
		return config.ExitConfig
	}
	core.ConfigureLogging()
	state := core.NewStore()
	defer state.Close()
	if err := Takedown(state, ref); err != nil {
		_, _ = fmt.Fprintln(out, "error: not taken down:", err)
		return 1
	}
	_, _ = fmt.Fprintln(out, "taken down", ref)
	return 0
}

// Run starts the program, waits until ctx is cancelled and calls what start
// returned to shut it down. A stop that comes while start is still blocking
// waits for it to return and then shuts down what it started, so nothing is
// left running behind a Run that has returned.
func Run(ctx context.Context, start func() (shutdown func(), err error)) error {
	type result struct {
		shutdown func()
		err      error
	}
	started := make(chan result, 1)
	go func() {
		shutdown, err := start()
		started <- result{shutdown, err}
	}()
	var r result
	select {
	case r = <-started:
	case <-ctx.Done():
		r = <-started
	}
	if r.err != nil {
		// A start that gave up because of the stop is a clean stop.
		if ctx.Err() != nil && errors.Is(r.err, context.Canceled) {
			return nil
		}
		return r.err
	}
	<-ctx.Done()
	if r.shutdown != nil {
		r.shutdown()
	}
	return nil
}
