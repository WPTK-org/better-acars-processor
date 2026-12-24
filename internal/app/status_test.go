package app_test

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// jsonNames lists the JSON names a type is written with, as paths: [] is an
// element of a list and {} a value of a map. A field of type any ends the path.
func jsonNames(t reflect.Type, prefix string) []string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array:
		return jsonNames(t.Elem(), prefix+"[]")
	case reflect.Map:
		return jsonNames(t.Elem(), prefix+"{}")
	case reflect.Struct:
	default:
		return nil
	}
	if t == reflect.TypeFor[time.Time]() {
		return nil
	}
	var names []string
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		names = append(names, path)
		names = append(names, jsonNames(f.Type, path)...)
	}
	return names
}

func wantNames(t *testing.T, what string, got, want []string) {
	t.Helper()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s: JSON names changed.\ngot  %q\nwant %q", what, got, want)
	}
}

// Every name in /api/status is fixed by the contract, and the page is built on them.
func TestStatusShape(t *testing.T) {
	wantNames(t, "Status", jsonNames(reflect.TypeFor[app.Status](), ""), []string{
		"version", "commit", "now", "hostStartedAt",
		"run", "run.id", "run.state", "run.startedAt", "run.mode", "run.lines",
		"timezone",
		"startOnly", "startOnly[].key", "startOnly[].value", "startOnly[].setBy", "startOnly[].about",
		"files", "files.config", "files.draft", "files.previous", "files.configExists", "files.draftExists", "files.previousExists", "files.changedOnDisk",
		"readOnly", "readOnly.reason",
		"warnings",
		"sources", "sources[].key", "sources[].name", "sources[].transport", "sources[].host", "sources[].port", "sources[].state", "sources[].since", "sources[].received", "sources[].lastMessageAt",
		"counts", "counts.received", "counts.skippedLines", "counts.queueDropped", "counts.queueDepth",
		"counts.intake", "counts.intake[].reason", "counts.intake[].count", "counts.intakeTotal",
		"counts.processed", "counts.filteredTotal", "counts.finished", "counts.waitingDelayed",
		"counts.steps", "counts.receivers", "counts.receivers{}.sent", "counts.receivers{}.failed",
		"recording", "recording.enabled", "recording.paused", "recording.lines", "recording.bytes", "recording.from", "recording.to",
		"apply", "replay", "preview",
	})
	wantNames(t, "StepCount", jsonNames(reflect.TypeFor[app.StepCount](), ""), []string{
		"reached", "filtered", "passed", "added", "nothing", "sent", "failed", "held", "waiting", "killed", "tries",
	})

	// What is served has those names, and a step has only the counts that apply to it.
	useProgramGlobals(t)
	f := testutil.NewFakeServer(t)
	host := servedHost(t, false)
	cfg := "ACARSProcessorSettings: {LogLevel: warn}\nSteps:\n" +
		"  - Filter: {Builtin: {TailCode: N00001}}\n" +
		"  - Annotate: {Label: {Enabled: true}}\n" +
		"  - Send: {Webhook: {URL: " + f.URL + ", Method: POST, PayloadGoTemplate: x}}\n"
	if err := host.Start(context.Background(), []byte(cfg), t.TempDir(), "shape.yaml"); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	var got map[string]any
	getJSON(t, host, "/api/status", &got)
	for _, name := range []string{"version", "commit", "now", "hostStartedAt", "run", "timezone", "startOnly", "files", "readOnly", "warnings", "sources", "counts", "recording", "apply", "replay", "preview"} {
		if _, ok := got[name]; !ok {
			t.Errorf("/api/status has no %q", name)
		}
	}
	steps := got["counts"].(map[string]any)["steps"].(map[string]any)
	keys := func(id string) []string {
		var names []string
		for name := range steps[id].(map[string]any) {
			names = append(names, name)
		}
		slices.Sort(names)
		return names
	}
	for id, want := range map[string][]string{
		"s1": {"filtered", "passed", "reached"},
		"s2": {"added", "nothing", "reached"},
		"s3": {"failed", "held", "killed", "reached", "sent", "tries", "waiting"},
	} {
		if !slices.Equal(keys(id), want) {
			t.Errorf("step %s has the counts %v, want %v", id, keys(id), want)
		}
	}
	run := got["run"].(map[string]any)
	if run["state"] != "running" || run["mode"] != "normal" || run["id"] != float64(1) || run["startedAt"] == nil {
		t.Errorf("run: %v", run)
	}
	if lines, ok := run["lines"].([]any); !ok || len(lines) != 0 {
		t.Errorf("run lines %v", run["lines"])
	}
	for _, name := range []string{"hostStartedAt", "now"} {
		if text, _ := got[name].(string); !strings.HasSuffix(text, "Z") {
			t.Errorf("%s %q is not UTC", name, text)
		}
	}
	// A list is [] and a map is {}, never null, for the page to loop over.
	lists := map[string]any{
		"warnings": got["warnings"], "sources": got["sources"], "startOnly": got["startOnly"],
		"run.lines":     run["lines"],
		"counts.intake": got["counts"].(map[string]any)["intake"],
	}
	for name, v := range lists {
		if list, ok := v.([]any); !ok || list == nil {
			t.Errorf("%s is %#v, want a list", name, v)
		}
	}
	counts := got["counts"].(map[string]any)
	for name, v := range map[string]any{"counts.steps": counts["steps"], "counts.receivers": counts["receivers"], "files": got["files"], "recording": got["recording"]} {
		if m, ok := v.(map[string]any); !ok || m == nil {
			t.Errorf("%s is %#v, want an object", name, v)
		}
	}
	// Another start is another run.
	host.Stop()
	if err := host.Start(context.Background(), []byte(cfg), t.TempDir(), "shape.yaml"); err != nil {
		t.Fatal(err)
	}
	var again map[string]any
	getJSON(t, host, "/api/status", &again)
	if next := again["run"].(map[string]any); next["id"] != float64(2) || next["startedAt"] == nil {
		t.Errorf("after a restart: %v", next)
	}
	// An unused section is null, never missing.
	for _, name := range []string{"apply", "replay", "preview", "readOnly"} {
		if got[name] != nil {
			t.Errorf("%s is %v", name, got[name])
		}
	}
}

// A start that fails takes the next run number, and has no start time.
func TestStatusOfFailedStart(t *testing.T) {
	useProgramGlobals(t)
	host := servedHost(t, false)
	if err := host.Start(context.Background(), []byte("Steps: [not a step\n"), t.TempDir(), "bad.yaml"); err == nil {
		t.Fatal("the config was accepted")
	}
	var got app.Status
	getJSON(t, host, "/api/status", &got)
	if got.Run.State != "failed" || got.Run.ID != 1 || got.Run.StartedAt != nil {
		t.Errorf("run after a failed start: %+v", got.Run)
	}
}

// getJSON reads a signed-in GET of the served Host into v.
func getJSON(t *testing.T, host *app.Host, path string, v any) {
	t.Helper()
	resp, err := http.DefaultClient.Do(signedGet(t, host, path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: %d %s", path, resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, v); err != nil {
		t.Fatalf("%s: %v: %s", path, err, body)
	}
}

// The page formats every time in the zone of the status, so it is the zone that
// the formatTime of a template uses, also when the setting is not there.
func TestStatusTimezoneMatchesFormatTime(t *testing.T) {
	const layout = "2006-01-02T15:04:05 -0700 MST"
	for name, tc := range map[string]struct{ setting, want string }{
		// An unset Timezone means UTC by design (core.DisplayZone), whether the
		// key is missing or empty; the America/New_York of the schema is only
		// the example a form offers.
		"unset":    {"", "UTC"},
		"empty":    {"Timezone: ''", "UTC"},
		"named":    {"Timezone: America/New_York", "America/New_York"},
		"explicit": {"Timezone: Europe/Berlin", "Europe/Berlin"},
	} {
		t.Run(name, func(t *testing.T) {
			useProgramGlobals(t)
			host := newHost(t, app.HostOptions{ConfigDir: t.TempDir()})
			cfg := "ACARSProcessorSettings: {LogLevel: warn, " + tc.setting + "}\nSteps: []\n"
			if err := host.Start(context.Background(), []byte(cfg), t.TempDir(), "zone.yaml"); err != nil {
				t.Fatal(err)
			}
			defer host.Stop()
			zone := host.Status().Timezone
			if zone != tc.want {
				t.Fatalf("timezone %q, want %q", zone, tc.want)
			}
			// 2026-07-01 and 2026-01-15, so that daylight saving shows.
			for _, seconds := range []int64{1782907200, 1768478400} {
				location, err := time.LoadLocation(zone)
				if err != nil {
					t.Fatal(err)
				}
				want := time.Unix(seconds, 0).In(location).Format(layout)
				got, err := core.RenderTemplate("t", fmt.Sprintf(`{{ formatTime %q %d }}`, layout, seconds), nil)
				if err != nil || got != want {
					t.Errorf("formatTime gave %q (%v), the status zone gives %q", got, err, want)
				}
			}
		})
	}
}

// The start-only settings are listed with what set each.
func TestStartOnlyList(t *testing.T) {
	setting := func(list []app.StartOnlySetting, key string) app.StartOnlySetting {
		t.Helper()
		for _, s := range list {
			if s.Key == key {
				return s
			}
		}
		t.Fatalf("no %s in %v", key, list)
		return app.StartOnlySetting{}
	}
	defer func(listen, port, logFile string, dry bool, path string) {
		app.ListenFlag, app.ProfilePortFlag, app.LogFilePath, core.DryRun, core.ConfigFilePath = listen, port, logFile, dry, path
	}(app.ListenFlag, app.ProfilePortFlag, app.LogFilePath, core.DryRun, core.ConfigFilePath)
	app.ListenFlag, app.ProfilePortFlag, app.LogFilePath, core.DryRun = "", "", "", false
	core.ConfigFilePath = "/etc/bap/config.yaml"
	t.Setenv(app.ListenEnv, "")
	t.Setenv(app.ProfilePortEnv, "")
	t.Setenv(app.ConfigEnv, "")

	// Nothing set: every value is the default.
	host := newHost(t, app.HostOptions{Listen: "127.0.0.1:15580"})
	list := host.Status().StartOnly
	var keys []string
	for _, s := range list {
		keys = append(keys, s.Key)
		if s.About == "" || s.SetBy != "default" {
			t.Errorf("%s: set by %q, about %q", s.Key, s.SetBy, s.About)
		}
	}
	if !slices.Equal(keys, []string{"-listen", "-c", "-log", "-profile-port", "-dry-run", "-i"}) {
		t.Errorf("keys %v", keys)
	}
	for key, want := range map[string]string{"-listen": "127.0.0.1:15580", "-c": "/etc/bap/config.yaml", "-log": "", "-profile-port": "off", "-dry-run": "off", "-i": "off"} {
		if got := setting(list, key).Value; got != want {
			t.Errorf("%s is %q, want %q", key, got, want)
		}
	}

	// The flag wins over the variable, which wins over the file.
	opts := app.HostOptions{Listen: "127.0.0.1:1", ProfilePort: 6060, FileListen: "127.0.0.1:2", FileProfilePort: 6061, Interactive: true}
	by := func() []app.StartOnlySetting { return newHost(t, opts).Status().StartOnly }
	if got := setting(by(), "-listen").SetBy; got != "config file" {
		t.Errorf("-listen from the file: %q", got)
	}
	if got := setting(by(), "-profile-port"); got.SetBy != "config file" || got.Value != "6060" {
		t.Errorf("-profile-port from the file: %+v", got)
	}
	t.Setenv(app.ListenEnv, "127.0.0.1:1")
	t.Setenv(app.ProfilePortEnv, "6060")
	t.Setenv(app.ConfigEnv, "/srv/config.yaml")
	if got := setting(by(), "-listen").SetBy; got != "environment" {
		t.Errorf("-listen from the variable: %q", got)
	}
	if got := setting(by(), "-profile-port").SetBy; got != "environment" {
		t.Errorf("-profile-port from the variable: %q", got)
	}
	if got := setting(by(), "-c").SetBy; got != "environment" {
		t.Errorf("-c from the variable: %q", got)
	}
	app.ListenFlag, app.ProfilePortFlag, app.LogFilePath, core.DryRun = "127.0.0.1:1", "6060", "/var/log/bap.log", true
	// -c is a flag of main, so this test has one of its own.
	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	flags.String("c", "", "the config")
	flags.String("log", "", "the log file")
	defer app.UseCommandLine(flags)()
	// A log file the flag did not give (the Windows service fills it in) is the default.
	if got := setting(by(), "-log"); got.SetBy != "default" || got.Value != "/var/log/bap.log" {
		t.Errorf("-log not given: %+v", got)
	}
	if err := flags.Set("log", "/var/log/bap.log"); err != nil {
		t.Fatal(err)
	}
	if err := flags.Set("c", "/srv/other.yaml"); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"-listen": "flag", "-profile-port": "flag", "-c": "flag", "-log": "flag", "-dry-run": "flag", "-i": "flag"} {
		if got := setting(by(), key); got.SetBy != want {
			t.Errorf("%s set by %q, want %q", key, got.SetBy, want)
		}
	}
	// Off by the flag, with a port in the variable and in the file.
	app.ProfilePortFlag, opts.ProfilePort = "0", 0
	if got := setting(by(), "-profile-port"); got.SetBy != "flag" || got.Value != "off" {
		t.Errorf("-profile-port 0: %+v", got)
	}
	if got := setting(by(), "-i").Value; got != "on" {
		t.Errorf("-i is %q", got)
	}
	if got := setting(by(), "-log").Value; got != "/var/log/bap.log" {
		t.Errorf("-log is %q", got)
	}
	// A server that is off says so.
	if got := setting(newHost(t, app.HostOptions{}).Status().StartOnly, "-listen").Value; got != "off" {
		t.Errorf("-listen with no server is %q", got)
	}
}

// oneSignal is a channel that tells of the first line a listener hears, and the
// handler that sends it. The test reads it once: a handler that waited to tell of
// more lines would keep the listener from ending.
func oneSignal() (<-chan struct{}, func([]byte)) {
	heard := make(chan struct{}, 1)
	return heard, func([]byte) {
		select {
		case heard <- struct{}{}:
		default:
		}
	}
}

// A source that listens is "listening" while it is bound, and has its last
// message and received count.
func TestListenSourceState(t *testing.T) {
	testutil.ResetStats(t)
	host := servedHost(t, false)
	host.SetFeeds([]core.Feed{
		{Name: "acars", Setting: "ACARS", ACARSJSONConnection: core.ACARSJSONConnection{Host: "127.0.0.1", Transport: core.TransportTCPListen}, Port: 15550},
		{Name: "vdlm2", Setting: "VDLM2", ACARSJSONConnection: core.ACARSJSONConnection{Host: "feeder", Transport: core.TransportUDPListen}, Port: 15555},
		{Name: "IMSL", Setting: "Additional[0]", ACARSJSONConnection: core.ACARSJSONConnection{Host: "router"}, Port: 15560},
	})
	source := func(name string) app.SourceStatus {
		t.Helper()
		for _, s := range host.Status().Sources {
			if s.Name == name {
				return s
			}
		}
		t.Fatalf("no source %s", name)
		return app.SourceStatus{}
	}
	// No run: every source is off.
	for _, name := range []string{"acars", "vdlm2", "IMSL"} {
		if s := source(name); s.State != "off" || s.Since != nil {
			t.Errorf("%s with no run: %+v", name, s)
		}
	}
	host.Attach(&app.Runner{})
	if s := source("acars"); s.State != "disconnected" || s.Transport != "tcp-listen" || s.Key != "ACARS" || s.Port != 15550 {
		t.Errorf("a listener that is not bound: %+v", s)
	}
	if s := source("IMSL"); s.Transport != "tcp" || s.Key != "Additional[0]" || s.Host != "router" {
		t.Errorf("a connection: %+v", s)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	lines, heard := oneSignal()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = app.ServeSenders(ctx, "acars", listener, heard)
	}()
	waitFor(t, "listening", func() bool { return source("acars").State == "listening" })
	if s := source("acars"); s.Since == nil || s.LastMessageAt != nil {
		t.Errorf("listening: %+v", s)
	}
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte(`{"tail":"N00001"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	<-lines
	waitFor(t, "a message", func() bool { return source("acars").LastMessageAt != nil })
	// A listener that hears nothing is not unhealthy.
	if code, body, err := healthz(host); err != nil || code != 200 {
		t.Errorf("healthz while listening: %d %s %v", code, body, err)
	}
	stop()
	<-done
	if s := source("acars"); s.State != "disconnected" {
		t.Errorf("after the listener stopped: %+v", s)
	}
	if code, body, err := healthz(host); err != nil || code != 200 {
		t.Errorf("healthz after a listener stopped: %d %s %v", code, body, err)
	}

	// The same for a datagram listener.
	packet, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop = context.WithCancel(context.Background())
	defer stop()
	udpDone := make(chan struct{})
	datagrams, heard := oneSignal()
	go func() {
		defer close(udpDone)
		_, _ = app.ServeDatagrams(ctx, "vdlm2", packet, heard)
	}()
	waitFor(t, "udp listening", func() bool { return source("vdlm2").State == "listening" })
	out, err := net.Dial("udp", packet.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	for range 50 {
		_, _ = out.Write([]byte(`{"tail":"N00002"}` + "\n"))
		select {
		case <-datagrams:
		case <-time.After(50 * time.Millisecond):
			continue
		}
		break
	}
	waitFor(t, "a datagram", func() bool { return source("vdlm2").LastMessageAt != nil })
	stop()
	<-udpDone
}

// Writers that each change a different part of one source's state at once must
// all be kept: updateSource loads the state, changes it and stores it, so
// without sourcesMu one writer's store overwrites another's change. The state is
// held by value in a sync.Map, so the race detector does not report that.
func TestSourceStateKeepsConcurrentChanges(t *testing.T) {
	testutil.ResetStats(t)
	const rounds, perKind = 3000, 4
	for round := range rounds {
		name := fmt.Sprintf("src%d", round)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range perKind {
			for _, change := range []func(string){app.SourceConnected, app.SourceDelivered, app.SourceListening} {
				wg.Go(func() {
					<-start
					change(name)
				})
			}
		}
		close(start)
		wg.Wait()
		v, ok := app.Sources.Load(name)
		if !ok {
			t.Fatalf("%s: no state", name)
		}
		s := v.(app.SourceState)
		if s.ConnectedAt.IsZero() || s.LastMessageAt.IsZero() || !s.Listening || !s.Listener {
			t.Fatalf("%s lost a change: %+v", name, s)
		}
	}
}

// A listener's state is cleared only after its senders are done: while senders
// are connected and still writing, stopping it must leave no handler running
// against a source that already reads as not listening.
func TestListenSourceNotListeningOnlyAfterSenders(t *testing.T) {
	testutil.ResetStats(t)
	host := newHost(t, app.HostOptions{ConfigDir: t.TempDir()})
	host.SetFeeds([]core.Feed{{Name: "acars", Setting: "ACARS", ACARSJSONConnection: core.ACARSJSONConnection{Host: "127.0.0.1", Transport: core.TransportTCPListen}, Port: 15550}})
	host.Attach(&app.Runner{})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var handling, notListeningWhileHandling atomic.Int64
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = app.ServeSenders(ctx, "acars", listener, func([]byte) {
			handling.Add(1)
			// The first line of each sender is held until the stop has begun,
			// and then looked at once the stop has had time to reach the state.
			<-ctx.Done()
			time.Sleep(100 * time.Millisecond)
			if v, ok := app.Sources.Load("acars"); !ok || !v.(app.SourceState).Listening {
				notListeningWhileHandling.Add(1)
			}
		})
	}()
	// Every sender connects before any of them writes: the stop below closes the
	// listener, and a sender that had not dialled yet would be refused.
	var wg sync.WaitGroup
	for range 4 {
		conn, err := net.Dial("tcp", listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			defer func() { _ = conn.Close() }()
			for {
				if _, err := conn.Write([]byte(`{"tail":"N00001"}` + "\n")); err != nil {
					return
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
	waitFor(t, "a sender being handled", func() bool { return handling.Load() >= 1 })
	stop()
	<-done
	wg.Wait()
	if n := notListeningWhileHandling.Load(); n != 0 {
		t.Errorf("%d lines were handled after the source read as not listening", n)
	}
	v, _ := app.Sources.Load("acars")
	if v.(app.SourceState).Listening {
		t.Errorf("still listening after ServeSenders returned: %+v", v)
	}
	if s := host.Status().Sources[0]; s.State != "disconnected" || s.LastMessageAt == nil {
		t.Errorf("after the stop: %+v", s)
	}
}

// The files and whether the file on disk is the one the run started with.
func TestStatusFiles(t *testing.T) {
	useProgramGlobals(t)
	dir := t.TempDir()
	path := dir + "/config.yaml"
	old := core.ConfigFilePath
	core.ConfigFilePath = path
	defer func() { core.ConfigFilePath = old }()
	host := newHost(t, app.HostOptions{ConfigDir: dir})
	data := []byte("ACARSProcessorSettings: {LogLevel: warn}\nSteps: []\n")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := host.Start(context.Background(), data, dir, path); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	files := host.Status().Files
	if files.Config != path || files.Draft != dir+"/config.draft.yaml" || files.Previous != dir+"/config.previous.yaml" {
		t.Errorf("paths %+v", files)
	}
	if !files.ConfigExists || files.DraftExists || files.PreviousExists || files.ChangedOnDisk {
		t.Errorf("%+v", files)
	}
	if err := os.WriteFile(path, append(data, "# edited\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/config.draft.yaml", data, 0o600); err != nil {
		t.Fatal(err)
	}
	if files := host.Status().Files; !files.ChangedOnDisk || !files.DraftExists {
		t.Errorf("after an edit: %+v", files)
	}
}

// The schema the build embeds is served to a session, as it is.
func TestSchemaServed(t *testing.T) {
	old := app.SchemaJSON
	defer func() { app.SchemaJSON = old }()
	app.SchemaJSON = []byte(`{"$schema":"made up","title":"test"}`)
	h := handlerFor(t, 0)
	if code, body := get(t, h, "x", "/api/schema"); code != 200 || body != string(app.SchemaJSON) {
		t.Errorf("%d %s", code, body)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/schema", nil)
	r.Host = "x"
	h.ServeHTTP(w, r)
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type %q", got)
	}
	// Without a session it is closed, like the rest.
	host := servedHost(t, false)
	resp, err := http.Get("http://" + host.Addr() + "/api/schema")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Errorf("without a session: %d", resp.StatusCode)
	}
}

// The kill switch's skips and the start of the run are in /metrics.
func TestMetricsKilledAndRunStarted(t *testing.T) {
	useProgramGlobals(t)
	host := servedHost(t, false)
	text := func() string {
		t.Helper()
		resp, err := http.DefaultClient.Do(signedGet(t, host, "/metrics"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}
	if body := text(); !strings.Contains(body, "acars_processor_run_started_seconds 0\n") || !strings.Contains(body, "acars_processor_killed_total 0\n") {
		t.Errorf("before a run:\n%s", body)
	}
	before := time.Now().Unix()
	if err := host.Start(context.Background(), []byte("ACARSProcessorSettings: {LogLevel: warn}\nSteps: []\n"), t.TempDir(), "m.yaml"); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	receivers.KilledSends.Add(3)
	var started int64
	for _, line := range strings.Split(text(), "\n") {
		if rest, ok := strings.CutPrefix(line, "acars_processor_run_started_seconds "); ok {
			started, _ = strconv.ParseInt(rest, 10, 64)
		}
	}
	if started < before || started > time.Now().Unix() {
		t.Errorf("run_started_seconds %d, the run began at %d", started, before)
	}
	if body := text(); !strings.Contains(body, "acars_processor_killed_total 3\n") || !strings.Contains(body, "# TYPE acars_processor_killed_total counter\n") {
		t.Errorf("killed:\n%s", body)
	}
}

// An answer that cannot be written as JSON is an error, not an empty page.
func TestAnswerThatCannotBeWritten(t *testing.T) {
	logs := captureLog(t)
	w := httptest.NewRecorder()
	app.WriteJSON(w, http.StatusOK, map[string]any{"at": time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)})
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), `"error":"internal"`) {
		t.Errorf("status %d, body %q", w.Code, w.Body)
	}
	if logs.Count("unable to write an answer") != 1 {
		t.Error("nothing was logged")
	}
	w = httptest.NewRecorder()
	app.WriteJSON(w, http.StatusOK, map[string]any{"a": "<b>"})
	if got := w.Body.String(); w.Code != http.StatusOK || got != "{\"a\":\"\\u003cb\\u003e\"}\n" || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("status %d, body %q", w.Code, got)
	}
}
