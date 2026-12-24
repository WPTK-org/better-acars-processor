package receivers_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// runSaved processes one saved message the way a worker does, in a start of its own.
func runSaved(t *testing.T, id uint) core.ACARSMessage {
	t.Helper()
	state := core.NewStore()
	defer state.Close()
	return runSavedIn(t, state, id)
}

func runSavedIn(t *testing.T, state *core.Store, id uint) core.ACARSMessage {
	t.Helper()
	item, err := app.LoadSaved(core.RowRef{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	queue := make(chan core.APMessageQeueueItem, 1)
	queue <- item
	close(queue)
	app.Work(context.Background(), queue, app.NewPipeline(config.Active.Steps, state).Process)
	var m core.ACARSMessage
	if err := core.DB.First(&m, id).Error; err != nil {
		t.Fatal(err)
	}
	return m
}

func deliveryDB(t *testing.T, enabled bool, url string) uint {
	t.Helper()
	testutil.NoRetryWait(t)
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{{Send: receivers.ReceiverStep{
		Webhook: receivers.WebHookReceiver{URL: url, PayloadGoTemplate: "x"},
	}}}})
	testutil.OpenDB(t, filepath.Join(t.TempDir(), "messages.db"))
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	core.Settings.Database.Enabled = enabled
	m := core.ACARSMessage{MessageText: "made up"}
	if err := core.DB.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	return m.ID
}

// A send that may still work later leaves the message for the next start, which
// gives up after three.
func TestUndeliveredMessageIsSentAtTheNextStart(t *testing.T) {
	id := deliveryDB(t, true, testutil.DownURL(t))
	logs := testutil.CaptureLogs(t)
	for start := 1; start <= 3; start++ {
		m := runSaved(t, id)
		if m.SendAttempts != start || m.Processed != (start == 3) {
			t.Errorf("start %d: %d attempts, processed %t", start, m.SendAttempts, m.Processed)
		}
	}
	if !strings.Contains(logs.String(), "giving up") {
		t.Error("giving up was not logged")
	}
	if _, ok := runSaved(t, id).Prepare()["ACARSMessage.SendAttempts"]; ok {
		t.Error("the attempt count is a message field")
	}
}

func TestPermanentFailureIsProcessed(t *testing.T) {
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
	if m := runSaved(t, deliveryDB(t, true, f.URL)); !m.Processed || m.SendAttempts != 0 {
		t.Errorf("%d attempts, processed %t", m.SendAttempts, m.Processed)
	}
}

// Without a database there is no next start to send it at.
func TestUndeliveredWithoutDatabaseIsProcessed(t *testing.T) {
	if m := runSaved(t, deliveryDB(t, false, testutil.DownURL(t))); !m.Processed {
		t.Error("not marked processed")
	}
}

// tracedSend sends m through step, and returns the row of its one receiver.
func tracedSend(s *core.Store, step receivers.ReceiverStep, raw string) (core.TraceRow, error) {
	trace := core.NewTrace()
	trace.Begin(core.TraceHead{}, []core.TraceRow{{StepID: "s1", Kind: core.KindSend, Result: core.ResultNotReached}})
	err := step.Send(s, core.Delivery{Message: testutil.TextMessage("MADE UP"), Raw: []byte(raw), Trace: trace})
	return trace.Snapshot().Rows[0], err
}

// A deleted webhook is said once, and not called again. What it did not get
// counts and shows as failed, without a log line for each message.
func TestDeletedDiscordWebhookIsDisabled(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.ResetStats(t)
	f, d := discordServer(t, http.StatusNotFound, nil)
	logs := testutil.CaptureLogs(t)
	step, state := receivers.ReceiverStep{Discord: d}, core.NewStore()
	for i := range 3 {
		row, err := tracedSend(state, step, "")
		if (err != nil) != (i == 0) || testutil.Pending(err) {
			t.Errorf("send %d: error %v, want one for the first only", i, err)
		}
		if row.Result != core.ResultFailed || len(row.Tries) != 1 || row.Tries[0].OK || row.Tries[0].Status != http.StatusNotFound {
			t.Errorf("send %d: %s, tries %+v", i, row.Result, row.Tries)
		}
	}
	if sent, failed := core.SentTo.Total(), core.SendFailures.Total(); sent != 0 || failed != 3 {
		t.Errorf("%d counted as sent and %d as failed, want 0 and 3", sent, failed)
	}
	if n := len(f.All()); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
	if n := strings.Count(logs.String(), "no longer exists"); n != 1 {
		t.Errorf("said %d times", n)
	}
}

// A line this instance has forwarded before is left out, which is not a send.
func TestForwardLoopIsNotCountedAsSent(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.ResetStats(t)
	step := receivers.ReceiverStep{Forward: receivers.ForwardReceiver{Address: strings.TrimPrefix(testutil.DownURL(t), "http://"), InstanceID: "made-up"}}
	row, err := tracedSend(core.NewStore(), step, `{"app":{"forwarded_by":["made-up"]}}`)
	if err != nil || row.Result != core.ResultSkipped || len(row.Tries) != 0 {
		t.Errorf("%s, tries %+v, error %v", row.Result, row.Tries, err)
	}
	if n := core.SentTo.Total() + core.SendFailures.Total(); n != 0 {
		t.Errorf("counted %d times", n)
	}
}

// A message whose public post the kill switch skipped is not sent again at the
// next start, whatever else failed, or the post would go out after all.
func TestKillSwitchSkipIsNotRunAgain(t *testing.T) {
	for name, delay := range map[string]string{"now": "", "delayed": "1h"} {
		f := testutil.NewFakeServer(t)
		id := deliveryDB(t, true, testutil.DownURL(t))
		stop := filepath.Join(t.TempDir(), "stop")
		if err := os.WriteFile(stop, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		core.Settings.PublicKillSwitchFile = stop
		config.Active.Steps = append(config.Active.Steps, config.ProcessingStep{Send: receivers.ReceiverStep{Discord: receivers.DiscordReceiver{
			URL: f.URL, PublicPosting: core.PublicPosting{Public: true, AllowUnredactedPublic: true}, PublicationDelay: core.PublicationDelay{Delay: delay},
		}}})
		logs := testutil.CaptureLogs(t)
		if m := runSaved(t, id); !m.Processed {
			t.Errorf("%s: left for the next start", name)
		}
		if !strings.Contains(logs.String(), "will not be tried again") {
			t.Errorf("%s: no warning: %s", name, logs.String())
		}
		if n := len(f.All()); n != 0 {
			t.Errorf("%s: %d requests reached Discord", name, n)
		}
	}
}

// A receiver that has the message is left out, and its row in the trace says so.
// Only what was sent or left out is noted: not what failed, for good or not.
func TestAReceiverThatHasTheMessageIsLeftOut(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NoRetryWait(t)
	f := testutil.NewFakeServer(t)
	status := http.StatusOK
	f.Respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }
	step := receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: f.URL, PayloadGoTemplate: "x"}}
	for i, c := range []struct {
		had    []string
		name   string
		status int
		result string
		has    string
	}{
		{nil, "Webhook/b", http.StatusOK, core.ResultSent, "Webhook/b "},
		{[]string{"Webhook/a"}, "Webhook/b", http.StatusOK, core.ResultSent, "Webhook/b "},
		{[]string{"Webhook/a", "Webhook/b"}, "Webhook/b", http.StatusOK, core.ResultSkipped, "Webhook/b "},
		{[]string{"Webhook/a"}, "Webhook/b", http.StatusTooManyRequests, core.ResultFailed, ""},
		{nil, "Webhook/b", http.StatusUnauthorized, core.ResultFailed, ""},
		// Another one has the same name.
		{[]string{"Webhook/b"}, "", http.StatusOK, core.ResultSent, ""},
	} {
		status = c.status
		before, has, trace := len(f.All()), "", core.NewTrace()
		trace.Begin(core.TraceHead{}, []core.TraceRow{{StepID: "s1", Kind: core.KindSend, Result: core.ResultNotReached}})
		err := step.Send(core.NewStore(), core.Delivery{Message: testutil.TextMessage("MADE UP"), Had: c.had, SentTo: &has, Names: []string{c.name}, Trace: trace})
		if got := trace.Snapshot().Rows[0].Result; got != c.result || has != c.has || (err != nil) != (c.result == core.ResultFailed) {
			t.Errorf("send %d: %s, %v, noted %q, want %s and %q", i, got, err, has, c.result, c.has)
		}
		if asked := len(f.All()) > before; asked != (c.result != core.ResultSkipped) {
			t.Errorf("send %d: a request was made: %t", i, asked)
		}
	}
}

// A Discord webhook that is gone is said once, and no error after that. It has none
// of those messages, and gets them if it is there again at the restart.
func TestAWebhookThatIsGoneHasNoMessages(t *testing.T) {
	f := testutil.NewFakeServer(t)
	first := deliveryDB(t, true, f.URL)
	second := core.ACARSMessage{MessageText: "made up"}
	if err := core.DB.Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	back := false
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !back && r.URL.Path == "/discord":
			w.WriteHeader(http.StatusNotFound)
		case !back:
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}
	config.Active.Steps[0].Send.Discord = receivers.DiscordReceiver{URL: f.URL + "/discord"}
	for _, back = range []bool{false, true} {
		before := len(f.All())
		state := core.NewStore() // of one start
		for i, id := range []uint{first, second.ID} {
			if m := runSavedIn(t, state, id); m.Processed != back || m.SentTo != "" {
				t.Errorf("back %t, message %d: processed %t, noted %q", back, i, m.Processed, m.SentTo)
			}
		}
		state.Close()
		discord := 0
		for _, r := range f.All()[before:] {
			if r.Path == "/discord" {
				discord++
			}
		}
		if want := map[bool]int{false: 1, true: 2}[back]; discord != want {
			t.Errorf("back %t: Discord was called %d times, want %d", back, discord, want)
		}
	}
}

// What was noted for one receiver must not count for another that has its settings,
// also when they were there together at a start in between.
func TestANameDoesNotOutliveASecondOfTheSame(t *testing.T) {
	f := testutil.NewFakeServer(t)
	id := deliveryDB(t, true, f.URL)
	away := config.ProcessingStep{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: testutil.DownURL(t), PayloadGoTemplate: "x"}}}
	hook := config.Active.Steps[0]
	refuse := false
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		if refuse {
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}
	for start, c := range []struct {
		steps  []config.ProcessingStep
		refuse bool
		noted  bool
		asked  bool
	}{
		{[]config.ProcessingStep{hook, away}, false, true, true},
		{[]config.ProcessingStep{hook, hook, away}, true, false, true},
		{[]config.ProcessingStep{hook}, false, false, true},
	} {
		before := len(f.All())
		config.Active.Steps, refuse = c.steps, c.refuse
		m := runSaved(t, id)
		if noted, asked := m.SentTo != "", len(f.All()) > before; noted != c.noted || asked != c.asked {
			t.Errorf("start %d: noted %q, asked %t, want %t and %t", start+1, m.SentTo, asked, c.noted, c.asked)
		}
	}
}

// A changed receiver gets the messages again, so every setting is in its name but a
// password, and nothing of them can be read there.
func TestTheNameOfAReceiverChangesWithItsSettings(t *testing.T) {
	var fill func(v reflect.Value)
	fill = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.String:
			v.SetString("made up")
		case reflect.Bool:
			v.SetBool(true)
		case reflect.Int:
			v.SetInt(1)
		case reflect.Uint8:
			v.SetUint(1)
		case reflect.Slice:
			v.Set(reflect.MakeSlice(v.Type(), 1, 1))
			fill(v.Index(0))
		case reflect.Struct:
			for i := range v.NumField() {
				fill(v.Field(i))
			}
		default:
			t.Fatalf("this test cannot set a %s", v.Type())
		}
	}
	step := new(receivers.ReceiverStep)
	for _, r := range step.Modules() {
		block, before := r.Info().Block, receivers.Recipient(r)
		if !regexp.MustCompile("^" + block + "/[0-9a-f]{16}$").MatchString(before) {
			t.Errorf("%s is named %q", block, before)
		}
		for _, field := range reflect.VisibleFields(reflect.TypeOf(r).Elem()) {
			if field.Anonymous {
				continue // its fields come by themselves
			}
			fill(reflect.ValueOf(r).Elem().FieldByIndex(field.Index))
			after := receivers.Recipient(r)
			if changed, want := after != before, !strings.HasSuffix(field.Name, "Password"); changed != want {
				t.Errorf("%s.%s changes the name: %t", block, field.Name, changed)
			}
			before = after
		}
	}
}

type laterHeader struct {
	receivers.WebHookReceiverHeaders
	Later map[string]int
}

type laterWebhook struct {
	receivers.WebHookReceiver
	Headers  []laterHeader
	Later    bool
	LaterOne struct{ Deep []string }
}

// A setting that a later version adds is empty at first, and must not make another
// name: every message that waits would go out twice.
func TestTheNameOfAReceiverIgnoresWhatIsEmpty(t *testing.T) {
	type headers = []receivers.WebHookReceiverHeaders
	hook := func(h headers) string {
		return receivers.Recipient(&receivers.WebHookReceiver{URL: "http://made-up.invalid", Headers: h})
	}
	if none, empty := hook(nil), hook(headers{}); none != empty {
		t.Errorf("%s with an empty list of headers, want %s as without one", empty, none)
	}
	// What is in a list keeps its place.
	names := map[string]bool{hook(nil): true}
	for _, h := range []headers{{{Name: "X"}}, {{Value: "X"}}, {{Name: "X"}, {}}, {{}, {Name: "X"}}} {
		names[hook(h)] = true
	}
	if len(names) != 5 {
		t.Errorf("%d names for 5 different settings", len(names))
	}
	// A setting of a later version, also of a header, as it is before anyone sets it.
	later := laterWebhook{Headers: make([]laterHeader, 1)}
	later.URL, later.Headers[0].Name = "http://made-up.invalid", "X"
	if got, want := receivers.Recipient(&later), hook(headers{{Name: "X"}}); got != want {
		t.Errorf("the later version names it %s, want %s", got, want)
	}
}
