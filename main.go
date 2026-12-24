package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	// Named time zones must work in small containers and on Windows.
	_ "time/tzdata"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

var (
	// Set at build time with -ldflags "-X main.version=... -X main.commit=... -X main.date=...".
	// A plain "go build" leaves these at their defaults.
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

func main() {
	// The helper the web interface runs a replay in. Not a flag: it is not in
	// the usage, and it takes nothing else.
	if len(os.Args) == 2 && os.Args[1] == app.ChildArg {
		os.Exit(app.ReplayChildMain())
	}
	app.BuildVersion, app.BuildCommit, app.BuildDate = version, commit, date
	core.WebhookUserAgent = core.UserAgent(version)
	app.SchemaJSON = schemaJSON
	var generateSchema, interactive, showVersion, check, askHealth, resetPassword bool
	var takedownRef string
	var replayFile string
	var signInTo, signOutOf string
	var testLLM bool
	fromEnvironment := os.Getenv(app.ConfigEnv)
	if fromEnvironment != "" {
		core.ConfigFilePath = fromEnvironment
	}
	flag.Usage = app.Usage
	// flags declaration using flag package
	flag.StringVar(&core.ConfigFilePath, "c", core.ConfigFilePath, "Config file path. Without it, config.yaml in the working folder, or else beside the program.")
	flag.StringVar(&app.LogFilePath, "log", "", "Write the log to this file instead of standard error. A Windows service without it writes better-acars-processor.log beside the config file.")
	flag.BoolVar(&generateSchema, "s", false, "Generate schema.json, examples/config_all_options.yaml and docs/default_fields.md, then exit. Run from the root of the source code.")
	flag.BoolVar(&interactive, "i", false, "Interactive - read from STDIN only.")
	flag.BoolVar(&check, "check", false, "Check the config without starting anything, then exit (78 if it cannot be used). With -s, check the generated files instead of writing them.")
	flag.StringVar(&replayFile, "replay", "", "Run saved JSON lines from this file (- for STDIN) through the config without sending or looking up anything, print totals and exit. With -dry-run, an LLM is asked and its answers printed.")
	flag.BoolVar(&core.DryRun, "dry-run", false, "Receive and process as usual, but log what would be sent instead of sending it. Uses a database in memory.")
	flag.StringVar(&app.ListenFlag, "listen", "", "Where the web server listens, HOST:PORT, or off to turn it off. Without it, $"+app.ListenEnv+", or else "+app.DefaultListen+". Set at start: Apply does not change it.")
	flag.StringVar(&app.ProfilePortFlag, "profile-port", "", "Debugging only: serve the Go profiler on this port, to this machine only. Without it, $"+app.ProfilePortEnv+". 0 is off, also when the variable or the file sets a port.")
	flag.BoolVar(&askHealth, "healthcheck", false, "Ask the running program's /healthz at the address -listen, $"+app.ListenEnv+" or the default gives, then exit: 1 if it is unhealthy. 0 when the server is off. A container's HEALTHCHECK does not see the flags the program was started with, only $"+app.ListenEnv+".")
	flag.BoolVar(&resetPassword, "reset-password", false, "Remove the web interface's password from auth.json beside the config, then exit. The program must be stopped. The next start prints a setup code.")
	flag.BoolVar(&showVersion, "version", false, "Print version, commit and build date, then exit.")
	flag.StringVar(&signInTo, "llm-signin", "", "Sign in to a model service in a browser (openrouter, chatgpt or gemini), keep the tokens in signin.json beside the config, then exit.")
	flag.StringVar(&signOutOf, "llm-signout", "", "End a sign-in made with -llm-signin, then exit.")
	flag.BoolVar(&testLLM, "llm-test", false, "Ask every configured model one made-up question, say which answer as asked, then exit.")
	flag.StringVar(&takedownRef, "takedown", "", "Delete a post, named by the reference the log gave when it was made (<step or digest>/<receiver>/<post ID>), then exit.")
	flag.Parse()
	configGiven := fromEnvironment != ""
	replaying, takingDown, signing := false, false, false
	flag.Visit(func(f *flag.Flag) {
		configGiven = configGiven || f.Name == "c"
		replaying = replaying || f.Name == "replay"
		takingDown = takingDown || f.Name == "takedown"
		signing = signing || f.Name == "llm-signin" || f.Name == "llm-signout"
	})
	// Either would otherwise start a live run that sends. flag stops at the
	// first argument that is not a flag, so later flags are lost too.
	if flag.NArg() > 0 || replaying && replayFile == "" {
		_, _ = fmt.Fprintf(flag.CommandLine.Output(), "-replay needs a file or -, and there are no other arguments than flags: %q\n\n", flag.Args())
		flag.Usage()
		os.Exit(2)
	}
	// An empty reference would start a live run, and a takedown does delete.
	if takingDown && (takedownRef == "" || replaying || core.DryRun) {
		_, _ = fmt.Fprintln(flag.CommandLine.Output(), "-takedown needs a reference, and does not go with -replay or -dry-run")
		flag.Usage()
		os.Exit(2)
	}
	// An empty name would start a live run.
	if signing && signInTo == "" && signOutOf == "" || signInTo != "" && signOutOf != "" {
		_, _ = fmt.Fprintln(flag.CommandLine.Output(), "give one of -llm-signin and -llm-signout a name")
		flag.Usage()
		os.Exit(2)
	}
	if program, err := os.Executable(); err == nil && !configGiven {
		core.ConfigFilePath = core.FindConfig(filepath.Dir(program))
	}

	if showVersion {
		fmt.Printf("better-acars-processor %s (commit %s, built %s)\n", version, commit, date)
		os.Exit(0)
	}

	// Generate schema only and then exit
	if generateSchema {
		config.CheckGeneratedOnly = check
		var updated bool
		updated = config.GenerateSchema() || updated
		updated = config.GenerateDocs() || updated
		if updated {
			log.Info(core.Content("Files are not up to date, exiting with nonzero status"))
			os.Exit(100)
		}
		os.Exit(0)
	}

	if askHealth {
		os.Exit(app.Healthcheck(os.Stdout))
	}

	if resetPassword {
		dir, err := filepath.Abs(filepath.Dir(core.ConfigFilePath))
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(app.ResetPassword(os.Stdout, dir))
	}

	if check {
		os.Exit(app.CheckConfig(os.Stdout))
	}

	if signing || testLLM {
		os.Exit(app.RunLLMCommand(signInTo, signOutOf))
	}

	if takedownRef != "" {
		os.Exit(app.RunTakedown(os.Stdout, takedownRef))
	}

	serveWith := func(ctx context.Context) int { return app.RunProgram(ctx, interactive, replayFile) }
	if code, isService := app.RunAsService(serveWith); isService {
		os.Exit(code)
	}
	os.Exit(serveWith(context.Background()))
}
