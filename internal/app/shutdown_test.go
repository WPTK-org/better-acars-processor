package app_test

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"gorm.io/gorm"
)

// startSending starts the program's queue on a database file, with a webhook
// step to f, which does not answer until release is closed, and waits for the
// first send of two messages.
func startSending(t *testing.T, f *testutil.FakeServer) (q *app.MessageQueue, stop, cancelWork context.CancelFunc, path string, release chan struct{}) {
	t.Helper()
	cancelWork = testutil.UseShutdownContext(t)
	release = make(chan struct{})
	f.Respond = func(http.ResponseWriter, *http.Request) { <-release }
	path = filepath.Join(t.TempDir(), "messages.db")
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{{Send: receivers.ReceiverStep{
		Webhook: receivers.WebHookReceiver{URL: f.URL, PayloadGoTemplate: "x"},
	}}}})
	testutil.OpenDB(t, path) // restores the globals startQueue replaces
	core.Settings.Database = core.ACARSProcessorDatabaseConfig{Enabled: true, SQLiteDatabasePath: path}
	ctx, stop := context.WithCancel(context.Background())
	q, err := app.StartQueue(ctx, app.QueueOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		app.Ingest("test", "", []byte(strings.TrimSpace(line(madeUpACARS, "MADE UP"))), q, q.Add)
	}
	testutil.Soon(t, f.Requests, "the first send")
	return q, stop, cancelWork, path, release
}

func processedRows(t *testing.T, path string) (processed []bool) {
	t.Helper()
	testutil.OpenDB(t, path)
	if err := core.DB.Model(&core.ACARSMessage{}).Order("id").Pluck("processed", &processed).Error; err != nil {
		t.Fatal(err)
	}
	return processed
}

// A stop lets the message in flight finish, takes no other, and closes the
// database, which nothing writes to afterwards.
func TestShutdownFinishesWorkInFlight(t *testing.T) {
	testutil.Bubble(t, func(t *testing.T) {
		f := testutil.NewBubbleServer(t)
		q, stop, cancelWork, path, release := startSending(t, f)
		stop()
		time.AfterFunc(9*time.Second, func() { close(release) })
		if err := q.Shutdown(cancelWork, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		var one int
		if err := core.DB.Raw("SELECT 1").Scan(&one).Error; err == nil {
			t.Error("the database is still open")
		}
		logs := testutil.CaptureLogs(t)
		app.Ingest("stdin", "", []byte(strings.TrimSpace(line(madeUpACARS, "TOO LATE"))), q, q.AddWait)
		if strings.Contains(logs.String(), "unable to save") {
			t.Error("wrote after closing")
		}
		if n := len(f.All()); n != 1 {
			t.Errorf("%d sends, want 1", n)
		}
		if got := processedRows(t, path); len(got) != 2 || !got[0] || got[1] {
			t.Errorf("processed = %v", got)
		}
	})
}

// Work that takes longer than the limit is cancelled and stays unprocessed.
func TestShutdownCancelsSlowWork(t *testing.T) {
	testutil.Bubble(t, func(t *testing.T) {
		q, stop, cancelWork, path, release := startSending(t, testutil.NewBubbleServer(t))
		defer close(release)
		stop()
		start := time.Now()
		if err := q.Shutdown(cancelWork, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); took != 10*time.Second {
			t.Errorf("took %s, want the 10 seconds and no more", took)
		}
		if got := processedRows(t, path); len(got) != 2 || got[0] || got[1] {
			t.Errorf("processed = %v", got)
		}
	})
}

// What waited behind a save that hung is dropped once the database is closed. That
// was in no count, and the counts of a run were lost with it.
func TestAStopLogsTheCounts(t *testing.T) {
	testutil.NewTestDB(t)
	testutil.ResetStats(t)
	core.Settings.Database.Enabled = true
	logs := captureLog(t)
	entered, release := make(chan struct{}), make(chan struct{})
	if err := core.DB.Callback().Create().Before("gorm:create").Register("test:hang", func(*gorm.DB) {
		close(entered)
		<-release
	}); err != nil {
		t.Fatal(err)
	}
	q := app.NewMessageQueue(10)
	conn := &madeUpPackets{datagrams: make(chan string), done: make(chan struct{})}
	ctx, stop := context.WithCancel(context.Background())
	q.Running.Go(func() {
		_, _ = app.ServeDatagrams(ctx, "test", conn, func(line []byte) { app.Ingest("test", "", line, q, q.Add) })
	})
	for range 5 {
		conn.datagrams <- line(madeUpACARS, "MADE UP")
	}
	<-entered
	stop()
	stopped := make(chan error, 1)
	go func() { stopped <- q.Shutdown(func() {}, 10*time.Millisecond) }()
	waitFor(t, "the stop to go on without it", func() bool { return logs.Count("some work did not stop") == 1 })
	close(release)
	if err := <-stopped; err != nil {
		t.Error(err)
	}
	if logs.Count("since start: ") != 1 || logs.Count("5 received, 0 lines skipped, 4 dropped at intake") != 1 {
		t.Errorf("logged %q", logs.messages)
	}
}

// A save that hangs, as on a frozen database server, does not hold up a stop
// for ever, and the database is not closed under it but when it ends.
func TestShutdownDoesNotWaitForAHungSave(t *testing.T) {
	testutil.NewTestDB(t)
	core.Settings.Database.Enabled = true // a disabled one has nothing to save for
	entered, release := make(chan struct{}), make(chan struct{})
	err := core.DB.Callback().Create().Before("gorm:create").Register("test:hang", func(*gorm.DB) {
		close(entered)
		<-release
	})
	if err != nil {
		t.Fatal(err)
	}
	var saveErr error
	err = core.DB.Callback().Create().After("gorm:create").Register("test:result", func(db *gorm.DB) { saveErr = db.Error })
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := core.DB.DB()
	if err != nil {
		t.Fatal(err)
	}
	q := app.NewMessageQueue(1)
	saved := make(chan struct{})
	go func() {
		defer close(saved)
		q.Save(&core.ACARSMessage{MessageText: "made up"})
	}()
	<-entered
	stopped := make(chan error, 1)
	go func() { stopped <- q.Shutdown(func() {}, time.Second) }()
	select {
	case err = <-stopped:
		if err == nil {
			t.Error("no error for the save left behind")
		}
		close(release)
		<-saved
		if saveErr != nil {
			t.Errorf("the database was closed under the save: %v", saveErr)
		}
		waitFor(t, "the database to be closed after the save", func() bool { return sqlDB.Ping() != nil })
	case <-time.After(core.CancelGrace + 5*time.Second):
		t.Error("still waiting")
		close(release)
		<-saved
		t.Log(<-stopped)
	}
}

// A source waiting for room in the queue does not hold up a stop.
func TestStopEndsWaitForRoom(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	q := app.NewMessageQueue(1)
	q.Stopping = ctx.Done()
	q.AddWait(core.APMessageQeueueItem{})
	stop()
	done := make(chan struct{})
	go func() {
		q.AddWait(core.APMessageQeueueItem{})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting")
	}
}

// Once the program is running, a stop shuts it down before run returns.
func TestRunShutsDown(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	shut := false
	err := app.Run(ctx, func() (func(), error) {
		time.AfterFunc(50*time.Millisecond, stop)
		return func() { shut = true }, nil
	})
	if err != nil || !shut {
		t.Errorf("error %v, shut down %t", err, shut)
	}
}
