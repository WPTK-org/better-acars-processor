package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// run processes one saved message the way a worker does.
func runSaved(t *testing.T, id uint) ACARSMessage {
	t.Helper()
	item, err := loadSaved(rowRef{id: id})
	if err != nil {
		t.Fatal(err)
	}
	queue := make(chan APMessageQeueueItem, 1)
	queue <- item
	close(queue)
	state := newStore()
	defer state.close()
	work(context.Background(), queue, newPipeline(config.Steps, state).process)
	var m ACARSMessage
	if err := db.First(&m, id).Error; err != nil {
		t.Fatal(err)
	}
	return m
}

func deliveryDB(t *testing.T, enabled bool, url string) uint {
	t.Helper()
	noRetryWait(t)
	useConfig(t, Config{Steps: []ProcessingStep{{Send: ReceiverStep{
		Webhook: WebHookReceiver{URL: url, PayloadGoTemplate: "x"},
	}}}})
	openDB(t, filepath.Join(t.TempDir(), "messages.db"))
	if err := migrate(); err != nil {
		t.Fatal(err)
	}
	config.ACARSProcessorSettings.Database.Enabled = enabled
	m := ACARSMessage{MessageText: "made up"}
	if err := db.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	return m.ID
}

// A send that may still work later leaves the message for the next start, which
// gives up after three.
func TestUndeliveredMessageIsSentAtTheNextStart(t *testing.T) {
	id := deliveryDB(t, true, downURL(t))
	logs := captureLogs(t)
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
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
	if m := runSaved(t, deliveryDB(t, true, f.URL)); !m.Processed || m.SendAttempts != 0 {
		t.Errorf("%d attempts, processed %t", m.SendAttempts, m.Processed)
	}
}

// Without a database there is no next start to send it at.
func TestUndeliveredWithoutDatabaseIsProcessed(t *testing.T) {
	if m := runSaved(t, deliveryDB(t, false, downURL(t))); !m.Processed {
		t.Error("not marked processed")
	}
}

// A deleted webhook is said once, and not called again.
func TestDeletedDiscordWebhookIsDisabled(t *testing.T) {
	f, d := discordServer(t, http.StatusNotFound, nil)
	logs := captureLogs(t)
	step, state := ReceiverStep{Discord: d}, newStore()
	if err := step.Send(state, Delivery{Message: receivedMessage()}); err == nil || pending(err) {
		t.Errorf("first send: %v", err)
	}
	for range 2 {
		if err := step.Send(state, Delivery{Message: receivedMessage()}); err != nil {
			t.Errorf("later send: %v", err)
		}
	}
	if n := len(f.all()); n != 1 {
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
		f := newFakeServer(t)
		id := deliveryDB(t, true, downURL(t))
		stop := filepath.Join(t.TempDir(), "stop")
		if err := os.WriteFile(stop, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		config.ACARSProcessorSettings.PublicKillSwitchFile = stop
		config.Steps = append(config.Steps, ProcessingStep{Send: ReceiverStep{Discord: DiscordReceiver{
			URL: f.URL, PublicPosting: PublicPosting{Public: true, AllowUnredactedPublic: true}, PublicationDelay: PublicationDelay{Delay: delay},
		}}})
		logs := captureLogs(t)
		if m := runSaved(t, id); !m.Processed {
			t.Errorf("%s: left for the next start", name)
		}
		if !strings.Contains(logs.String(), "will not be tried again") {
			t.Errorf("%s: no warning: %s", name, logs.String())
		}
	}
}
