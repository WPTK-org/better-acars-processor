package app_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
	app.TakeUnwritten(core.OpenedDatabase())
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

// startIn starts a run without workers whose messages are saved in the file at path,
// so that a test handles them itself.
func startIn(t *testing.T, path string) (q *app.MessageQueue, stop func()) {
	t.Helper()
	core.Settings.Database = core.ACARSProcessorDatabaseConfig{Enabled: true, SQLiteDatabasePath: path}
	core.Settings.ACARSHub.MaxConcurrentRequests = 0
	ctx, cancel := context.WithCancel(context.Background())
	q, err := app.StartQueue(ctx, app.QueueOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return q, func() {
		cancel()
		if err := q.Shutdown(func() {}, core.ShutdownGrace); err != nil {
			t.Error(err)
		}
	}
}

// receive saves n messages and takes them from the queue.
func receive(q *app.MessageQueue, n int) (items []core.APMessageQeueueItem) {
	for range n {
		app.Ingest("test", "", []byte(strings.TrimSpace(line(madeUpACARS, "MADE UP"))), q, q.Add)
		items = append(items, <-q.Messages)
	}
	return items
}

// refuseUpdates makes the database in the open file take no update, also after it
// is opened again, until the trigger is dropped.
func refuseUpdates(t *testing.T) {
	t.Helper()
	if err := core.DB.Exec("CREATE TRIGGER made_up BEFORE UPDATE ON acars_messages BEGIN SELECT RAISE(FAIL, 'made-up fault'); END").Error; err != nil {
		t.Fatal(err)
	}
}

func waitingRows(t *testing.T) []core.RowRef {
	t.Helper()
	refs, err := app.Backlog()
	if err != nil {
		t.Fatal(err)
	}
	return refs
}

// An Apply starts another run in the same database. What was handled in the run
// before and could not be marked so is not handled again.
func TestMarksThatFailedOutliveTheRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages.db")
	useProgramGlobals(t)
	logs := captureLog(t)
	q, stop := startIn(t, path)
	items := receive(q, 3)
	refuseUpdates(t)
	app.MarkProcessed(items[0])
	app.MarkProcessed(items[1])
	stop()

	// The database still takes nothing, but the marks are known.
	_, stop = startIn(t, path)
	if logs.Count("Loaded 1 unprocessed messages") != 1 {
		t.Errorf("logged %q, want that the third message waits", logs.messages)
	}
	if err := core.DB.Exec("DROP TRIGGER made_up").Error; err != nil {
		t.Fatal(err)
	}
	stop()

	logs.Clear()
	_, stop = startIn(t, path)
	defer stop()
	if got, want := waitingRows(t), []core.RowRef{{ID: 3}}; !slices.Equal(got, want) || logs.Count("Loaded 1 unprocessed messages") != 1 {
		t.Errorf("waiting: %v, want %v; logged %q", got, want, logs.messages)
	}
}

// The numbers of one database are those of other messages in another. No mark goes
// there: none that is left from the run before, and none of a worker that is late.
func TestNoMarkGoesToAnotherDatabase(t *testing.T) {
	dir := t.TempDir()
	useProgramGlobals(t)
	logs := captureLog(t)
	second := filepath.Join(dir, "second.db")
	q, stop := startIn(t, second)
	receive(q, 3)
	stop()

	q, stop = startIn(t, filepath.Join(dir, "first.db"))
	items := receive(q, 3)
	refuseUpdates(t)
	app.MarkProcessed(items[1])
	app.MarkProcessed(items[2])
	stop()

	logs.Clear()
	_, stop = startIn(t, second)
	defer stop()
	if logs.Count("2 handled messages of the one before") != 1 {
		t.Errorf("logged %q, want that two marks are dropped", logs.messages)
	}
	app.MarkProcessed(items[0])
	if left, err := app.WriteUnwritten(); left != 0 || err != nil {
		t.Errorf("%d marks are kept, %v", left, err)
	}
	if got, want := waitingRows(t), []core.RowRef{{ID: 1}, {ID: 2}, {ID: 3}}; !slices.Equal(got, want) {
		t.Errorf("waiting in the second database: %v, want %v", got, want)
	}
}

// The same for what is deleted: a pruning that was reading when its run ended took
// the numbers to the database that was open by then.
func TestAPruningKeepsToItsDatabase(t *testing.T) {
	dir := t.TempDir()
	useProgramGlobals(t)
	captureLog(t)
	q, stop := startIn(t, filepath.Join(dir, "second.db"))
	defer stop()
	receive(q, 2)
	open := core.DB
	testutil.OpenDB(t, filepath.Join(dir, "first.db"))
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	core.Settings.Database.RetentionDays = 1
	addRows(t, 2, 3, true, "OLD")
	if err := core.DB.Callback().Query().After("gorm:query").Register("test:next_run", func(*gorm.DB) { core.DB = open }); err != nil {
		t.Fatal(err)
	}
	if err := app.PruneDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := waitingRows(t), []core.RowRef{{ID: 1}, {ID: 2}}; !slices.Equal(got, want) {
		t.Errorf("waiting in the second database: %v, want %v", got, want)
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
	app.TakeUnwritten(core.OpenedDatabase())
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
