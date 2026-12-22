package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func newYork(t *testing.T) *time.Location {
	t.Helper()
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	return zone
}

// A digest keeps its wall clock time over the clock changes, each counts from
// where the one before stopped, and none runs twice.
func TestDigestSchedule(t *testing.T) {
	zone := newYork(t)
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	daily := DigestConfig{Schedule: "daily", Time: "08:00"}
	weekly := DigestConfig{Schedule: "weekly", Time: "08:00", Weekday: "Sunday"}
	repeated := DigestConfig{Schedule: "daily", Time: "01:30"}
	for name, c := range map[string]struct {
		digest             DigestConfig
		after, want, since string
	}{
		"spring forward": {daily, "2026-03-07T08:00:00-05:00", "2026-03-08T08:00:00-04:00", "2026-03-07T08:00:00-05:00"},
		"fall back":      {daily, "2026-10-31T09:00:00-04:00", "2026-11-01T08:00:00-05:00", "2026-10-31T08:00:00-04:00"},
		"weekly":         {weekly, "2026-03-02T00:00:00-05:00", "2026-03-08T08:00:00-04:00", "2026-03-01T08:00:00-05:00"},
		"hour twice":     {repeated, "2026-11-01T01:30:00-04:00", "2026-11-02T01:30:00-05:00", "2026-11-01T01:30:00-04:00"},
	} {
		run := c.digest.next(at(c.after), zone)
		if !run.Equal(at(c.want)) || !c.digest.since(run).Equal(at(c.since)) {
			t.Errorf("%s: %s since %s", name, run.Format(time.RFC3339), c.digest.since(run).Format(time.RFC3339))
		}
	}
}

// The loop on its own clock sends at the due time, counting both tables.
func TestDigestIsSent(t *testing.T) {
	logs := captureLogs(t)
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"id":"7"}`) }
	useConfig(t, Config{Digest: DigestConfig{Schedule: "daily", Time: "08:00",
		Send: ReceiverStep{Discord: DiscordReceiver{URL: f.URL}}}})
	openDB(t, filepath.Join(t.TempDir(), "messages.db"))
	config.ACARSProcessorSettings.Timezone = "America/New_York"
	if err := migrate(); err != nil {
		t.Fatal(err)
	}
	zone := newYork(t)
	clock := time.Date(2026, 3, 8, 7, 59, 30, 0, zone)
	due := time.Date(2026, 3, 8, 8, 0, 0, 0, zone)
	for created, tail := range map[time.Time]string{
		due.Add(-time.Minute):    ".N00001",
		due.Add(-2 * time.Hour):  "N00001",
		due.Add(-22 * time.Hour): "N00002",
		// Outside the 23 hours this day's digest covers, and at its end.
		due.Add(-24 * time.Hour): "N00003",
		due:                      "N00004",
	} {
		m := ACARSMessage{Kind: kindACARS, Label: "H1", AircraftTailCode: tail}
		m.CreatedAt = created.Local()
		if err := db.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
	}
	v := VDLM2Message{Kind: kindCPDLC}
	v.VDL2.AVLC.ACARS.Registration, v.VDL2.AVLC.ACARS.Label = ".N00002", "AA"
	v.CreatedAt = due.Add(-time.Hour).Local()
	if err := db.Create(&v).Error; err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	sleeps := 0
	digestLoop(ctx, newStore(), func() time.Time { return clock }, func(_ context.Context, wait time.Duration) {
		if sleeps++; sleeps > 1 {
			cancel()
			return
		}
		clock = clock.Add(wait)
	})

	got := decodeDiscord(t, onlyRequest(t, f).Body).Content
	for _, want := range []string{
		"Daily digest, 2026-03-07 08:00 EST to 2026-03-08 08:00 EDT",
		"Messages: 4 (ACARS 3, CPDLC 1)",
		"Unique tails: 2",
		"Top labels: H1 (3), AA (1)",
		"Top tails: N00001 (2), N00002 (2)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %s", want, got)
		}
	}
	if !strings.Contains(logs.String(), "digest/Discord/7") {
		t.Errorf("no takedown reference: %s", logs.String())
	}
}

func TestDryRunSendsNoDigest(t *testing.T) {
	useConfig(t, Config{Digest: DigestConfig{Schedule: "daily"}})
	dryRun = true
	t.Cleanup(func() { dryRun = false })
	digestLoop(t.Context(), newStore(), time.Now, func(context.Context, time.Duration) {
		t.Fatal("a dry run waited to send a digest")
	})
}

// The digest's post is taken down by its own reference.
func TestDigestTakedown(t *testing.T) {
	f := newFakeServer(t)
	useConfig(t, Config{Digest: DigestConfig{Send: ReceiverStep{Discord: DiscordReceiver{URL: f.URL}}}})
	if err := takedown(newStore(), "digest/Discord/7"); err != nil {
		t.Fatal(err)
	}
	if r := onlyRequest(t, f); r.Method != http.MethodDelete || r.Path != "/messages/7" {
		t.Errorf("%s %s", r.Method, r.Path)
	}
}

// A delayed digest has its own queue, and the kill switch stops it.
func TestDigestDelayAndKillSwitch(t *testing.T) {
	f := newFakeServer(t)
	receiver := DiscordReceiver{URL: f.URL, PublicPosting: PublicPosting{Public: true, AllowUnredactedPublic: true}, PublicationDelay: PublicationDelay{Delay: "1h"}}
	useConfig(t, Config{})
	s := newStore()
	t.Cleanup(s.close)
	for _, step := range []int{digestStep, 1} {
		if err := (ReceiverStep{Discord: receiver}).Send(s, Delivery{Message: textMessage("made up"), Step: step}); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.delays) != 2 {
		t.Errorf("%d queues, want one for the digest and one for the step", len(s.delays))
	}
	stop := filepath.Join(t.TempDir(), "stop")
	if err := os.WriteFile(stop, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	config.ACARSProcessorSettings.PublicKillSwitchFile = stop
	if err := sendTo(s, &receiver, Delivery{Message: textMessage("made up"), Step: digestStep}); err != nil || len(f.requests) != 0 {
		t.Errorf("%v, %d requests", err, len(f.requests))
	}
}

// The digest's receivers are checked and their secrets read as a step's are.
func TestDigestConfig(t *testing.T) {
	const database = "ACARSProcessorSettings:\n  Database: {Enabled: true}\n"
	const discord = "Discord: {URL: \"file:hook\"}"
	for name, c := range map[string]struct{ yaml, problem string }{
		"good":          {database + "Digest: {Schedule: daily, Send: {" + discord + "}}", ""},
		"no database":   {"Digest: {Schedule: daily, Send: {" + discord + "}}", "Database must be Enabled"},
		"no schedule":   {database + "Digest: {Send: {" + discord + "}}", "Schedule is not set"},
		"no receiver":   {database + "Digest: {Schedule: daily}", "no configured receiver"},
		"bad values":    {database + "Digest: {Schedule: hourly, Time: 8am, Weekday: Someday, Send: {" + discord + "}}", `(?s)Schedule .*Time .*Weekday`},
		"short history": {"ACARSProcessorSettings:\n  Database: {Enabled: true, RetentionDays: 7}\nDigest: {Schedule: weekly, Send: {" + discord + "}}", "needs 8 days"},
		"one day":       {"ACARSProcessorSettings:\n  Database: {Enabled: true, RetentionDays: 1}\nDigest: {Schedule: daily, Send: {" + discord + "}}", "needs 2 days"},
		"enough":        {"ACARSProcessorSettings:\n  Database: {Enabled: true, RetentionDays: 8}\nDigest: {Schedule: weekly, Send: {" + discord + "}}", ""},
		"memory":        {"ACARSProcessorSettings:\n  Database: {Enabled: true, SQLiteDatabasePath: \":memory:\"}\nDigest: {Schedule: weekly, Send: {" + discord + "}}", "needs 8 days"},
		"public":        {database + "Digest: {Schedule: daily, Send: {Discord: {URL: \"file:hook\", Public: true}}}", "digest: Discord is Public"},
		"forward":       {database + "Digest: {Schedule: daily, Send: {Forward: {Address: \"example.invalid:5550\"}}}", "decoder lines"},
	} {
		useConfig(t, Config{})
		old := configFilePath
		t.Cleanup(func() { configFilePath = old })
		dir := t.TempDir()
		configFilePath = filepath.Join(dir, "config.yaml")
		for file, content := range map[string]string{"config.yaml": c.yaml + "\n", "hook": "http://example.invalid/hook\n"} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		_, err := LoadConfig()
		switch {
		case c.problem == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.problem == "":
			if d := config.Digest; d.Send.Discord.URL != "http://example.invalid/hook" || d.Time != "00:00" {
				t.Errorf("%s: %q at %q", name, d.Send.Discord.URL, d.Time)
			}
		case err == nil || !regexp.MustCompile(c.problem).MatchString(err.Error()):
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Havana's clocks skip midnight, the default time: the digest of that day is
// due on that day, and the next one counts from it.
func TestDigestSkippedMidnight(t *testing.T) {
	zone, err := time.LoadLocation("America/Havana")
	if err != nil {
		t.Fatal(err)
	}
	// Sunday 9 March 2025 starts at 01:00.
	due := time.Date(2025, 3, 9, 1, 0, 0, 0, zone)
	for name, c := range map[string]struct {
		digest      DigestConfig
		since, next time.Time
	}{
		"daily": {DigestConfig{Schedule: "daily"},
			time.Date(2025, 3, 8, 0, 0, 0, 0, zone), time.Date(2025, 3, 10, 0, 0, 0, 0, zone)},
		"weekly": {DigestConfig{Schedule: "weekly", Weekday: "Sunday"},
			time.Date(2025, 3, 2, 0, 0, 0, 0, zone), time.Date(2025, 3, 16, 0, 0, 0, 0, zone)},
	} {
		run := c.digest.next(time.Date(2025, 3, 8, 12, 0, 0, 0, zone), zone)
		if !run.Equal(due) || !c.digest.since(run).Equal(c.since) {
			t.Errorf("%s: %s since %s", name, run, c.digest.since(run))
		}
		after := c.digest.next(run, zone)
		if !after.Equal(c.next) || !c.digest.since(after).Equal(due) {
			t.Errorf("%s: then %s since %s", name, after, c.digest.since(after))
		}
	}
}

// A config whose only receiver is the digest's has a receiver.
func TestDigestReceiverCounts(t *testing.T) {
	useConfig(t, Config{Digest: DigestConfig{Schedule: "daily", Send: ReceiverStep{Discord: DiscordReceiver{URL: "http://example.invalid"}}}})
	for _, warning := range stepWarnings(config) {
		if strings.Contains(warning, "no receiver") {
			t.Error(warning)
		}
	}
	if got := startupSummary(false); !strings.Contains(got, "receivers: Discord") {
		t.Error(got)
	}
}
