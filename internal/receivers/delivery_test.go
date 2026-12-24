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

// run processes one saved message the way a worker does.
func runSaved(t *testing.T, id uint) core.ACARSMessage {
	t.Helper()
	item, err := app.LoadSaved(core.RowRef{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	queue := make(chan core.APMessageQeueueItem, 1)
	queue <- item
	close(queue)
	state := core.NewStore()
	defer state.Close()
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
	}
}

// A receiver that has the message is left out, and its row in the trace says so.
// Only what was sent is noted: not what failed, for good or not.
func TestAReceiverThatHasTheMessageIsLeftOut(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NoRetryWait(t)
	f := testutil.NewFakeServer(t)
	status := http.StatusOK
	f.Respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }
	step := receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: f.URL, PayloadGoTemplate: "x"}}
	for i, c := range []struct {
		had    string
		status int
		result string
		has    string
	}{
		{"", http.StatusOK, core.ResultSent, "Webhook/b/1 "},
		{"Webhook/a/1 ", http.StatusOK, core.ResultSent, "Webhook/a/1 Webhook/b/1 "},
		{"Webhook/a/1 Webhook/b/1 ", http.StatusOK, core.ResultSkipped, "Webhook/a/1 Webhook/b/1 "},
		{"Webhook/b/11 ", http.StatusTooManyRequests, core.ResultFailed, "Webhook/b/11 "},
		{"", http.StatusUnauthorized, core.ResultFailed, ""},
	} {
		status = c.status
		before, had, trace := len(f.All()), c.had, core.NewTrace()
		trace.Begin(core.TraceHead{}, []core.TraceRow{{StepID: "s1", Kind: core.KindSend, Result: core.ResultNotReached}})
		err := step.Send(core.NewStore(), core.Delivery{Message: testutil.TextMessage("MADE UP"), SentTo: &had, Names: []string{"Webhook/b/1"}, Trace: trace})
		if got := trace.Snapshot().Rows[0].Result; got != c.result || had != c.has || (err != nil) != (c.result == core.ResultFailed) {
			t.Errorf("send %d: %s, %v, noted %q, want %s and %q", i, got, err, had, c.result, c.has)
		}
		if asked := len(f.All()) > before; asked != (c.result != core.ResultSkipped) {
			t.Errorf("send %d: a request was made: %t", i, asked)
		}
	}
}

// A changed receiver gets the messages again, so every setting is in its name but a
// password, and nothing of them can be read there.
func TestTheNameOfAReceiverChangesWithItsSettings(t *testing.T) {
	step := new(receivers.ReceiverStep)
	for _, r := range step.Modules() {
		block, before := r.Info().Block, receivers.Recipient(r)
		if !regexp.MustCompile("^" + block + "/[0-9a-f]{16}$").MatchString(before) {
			t.Errorf("%s is named %q", block, before)
		}
		for _, field := range reflect.VisibleFields(reflect.TypeOf(r).Elem()) {
			v := reflect.ValueOf(r).Elem().FieldByIndex(field.Index)
			switch v.Kind() {
			case reflect.String:
				v.SetString("made up")
			case reflect.Bool:
				v.SetBool(true)
			case reflect.Int:
				v.SetInt(1)
			case reflect.Slice:
				v.Set(reflect.MakeSlice(v.Type(), 1, 1))
			case reflect.Struct:
				if field.Anonymous {
					continue // its fields come by themselves
				}
				fallthrough
			default:
				t.Fatalf("%s.%s: this test cannot set a %s", block, field.Name, v.Kind())
			}
			after := receivers.Recipient(r)
			if changed, want := after != before, !strings.HasSuffix(field.Name, "Password"); changed != want {
				t.Errorf("%s.%s changes the name: %t", block, field.Name, changed)
			}
			before = after
		}
	}
}
