package receivers_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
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

// A deleted webhook is said once, and not called again.
func TestDeletedDiscordWebhookIsDisabled(t *testing.T) {
	f, d := discordServer(t, http.StatusNotFound, nil)
	logs := testutil.CaptureLogs(t)
	step, state := receivers.ReceiverStep{Discord: d}, core.NewStore()
	if err := step.Send(state, core.Delivery{Message: testutil.ReceivedMessage()}); err == nil || testutil.Pending(err) {
		t.Errorf("first send: %v", err)
	}
	for range 2 {
		if err := step.Send(state, core.Delivery{Message: testutil.ReceivedMessage()}); err != nil {
			t.Errorf("later send: %v", err)
		}
	}
	if n := len(f.All()); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
	if n := strings.Count(logs.String(), "no longer exists"); n != 1 {
		t.Errorf("said %d times", n)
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
