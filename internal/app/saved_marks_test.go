package app_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"gorm.io/gorm"
)

// failUpdates makes every update of a row fail, as a full disk or a server that is
// away does, until end is called.
func failUpdates(t *testing.T) (end func()) {
	t.Helper()
	const name = "test:no_updates"
	db := core.DB
	if err := db.Callback().Update().Before("gorm:update").Register(name, func(tx *gorm.DB) {
		_ = tx.AddError(errors.New("made-up full disk"))
	}); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := db.Callback().Update().Remove(name); err != nil {
			t.Fatal(err)
		}
	}
}

// A message that was sent and could not be marked so stayed unprocessed, and was
// sent again at the next start, weeks later or not.
func TestAMarkThatFailedIsWrittenLater(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	core.Settings.Database.Enabled = true
	captureLog(t)
	q := app.NewMessageQueue(3)
	for _, format := range []string{madeUpACARS, madeUpVDLM2, madeUpACARS} {
		app.Ingest("test", "", []byte(strings.TrimSpace(line(format, "MADE UP"))), q, q.Add)
	}
	end := failUpdates(t)
	app.MarkProcessed(<-q.Messages)
	app.MarkProcessed(<-q.Messages)
	if left, err := app.WriteUnwritten(); left != 2 || err == nil {
		t.Errorf("%d marks are left, %v: want both, and the error", left, err)
	}
	end()
	if left, err := app.WriteUnwritten(); left != 0 || err != nil {
		t.Errorf("%d marks are left, %v", left, err)
	}
	// Only the message that was not handled.
	refs, err := app.Backlog()
	if want := []core.RowRef{{ID: 2}}; err != nil || !slices.Equal(refs, want) {
		t.Errorf("waiting for the next start: %v, %v, want %v", refs, err, want)
	}
}

// A stop tries once more before it closes the database.
func TestAStopWritesTheMarksThatFailed(t *testing.T) {
	q, stop, cancelWork, path, f, release := startSending(t)
	logs := captureLog(t)
	end := failUpdates(t)
	close(release)
	<-f.Requests
	waitFor(t, "two marks that fail", func() bool { return logs.Count("unable to update") == 2 })
	end()
	stop()
	if err := q.Shutdown(cancelWork, core.ShutdownGrace); err != nil {
		t.Fatal(err)
	}
	if got := processedRows(t, path); !slices.Equal(got, []bool{true, true}) {
		t.Errorf("processed = %v, want both", got)
	}
}

// A database that takes nothing showed in the log only. One failure is not an
// outage, however long it is until the next message.
func TestHealthTellsOfADatabaseThatFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		testutil.ResetStats(t)
		healthy := func() bool {
			w := httptest.NewRecorder()
			app.ServeHealth(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
			return w.Code == http.StatusOK
		}
		failed, was := errors.New("made-up full disk"), true
		for _, step := range []struct {
			after   time.Duration
			err     error
			healthy bool
		}{
			{0, failed, true},
			{4 * time.Hour, nil, true},
			{time.Hour, failed, true},
			{time.Minute, failed, true},
			{2 * time.Minute, failed, false},
			{time.Hour, failed, false},
			{time.Second, nil, true},
			{time.Second, failed, true},
		} {
			time.Sleep(step.after)
			if healthy() != was {
				t.Errorf("%s without a write changed the health from %t", step.after, was)
			}
			app.DatabaseWrote(step.err)
			if got := healthy(); got != step.healthy {
				t.Errorf("%s later, after %v: healthy %t, want %t", step.after, step.err, got, step.healthy)
			}
			was = step.healthy
		}
	})
}

func TestDatabaseFailuresAreCounted(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	testutil.ResetStats(t)
	core.Settings.Database.Enabled = true
	captureLog(t)
	q := app.NewMessageQueue(2)
	send := func() { app.Ingest("test", "", []byte(strings.TrimSpace(line(madeUpACARS, "MADE UP"))), q, q.Add) }
	send()
	endUpdates := failUpdates(t)
	app.MarkProcessed(<-q.Messages)
	_, _ = app.WriteUnwritten() // the same mark again
	endUpdates()
	end := failCommits(t)
	send()
	end()
	if n := app.DatabaseFailures.Load(); n != 2 {
		t.Errorf("%d failures counted, want a mark and a save", n)
	}
	if text := app.StatsLine(0); !strings.Contains(text, "2 database writes failed") {
		t.Errorf("the summary is %q", text)
	}
}
