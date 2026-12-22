package main

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

// startSending starts the program's queue on a database file, with a webhook
// step that does not answer until release is closed, and waits for the first
// send of two messages.
func startSending(t *testing.T) (q *messageQueue, stop, cancelWork context.CancelFunc, path string, f *fakeServer, release chan struct{}) {
	t.Helper()
	cancelWork = useShutdownContext(t)
	f = newFakeServer(t)
	release = make(chan struct{})
	f.respond = func(http.ResponseWriter, *http.Request) { <-release }
	path = filepath.Join(t.TempDir(), "messages.db")
	useConfig(t, Config{Steps: []ProcessingStep{{Send: ReceiverStep{
		Webhook: WebHookReceiver{URL: f.URL, PayloadGoTemplate: "x"},
	}}}})
	openDB(t, path) // restores the globals startQueue replaces
	config.ACARSProcessorSettings.Database = ACARSProcessorDatabaseConfig{Enabled: true, SQLiteDatabasePath: path}
	ctx, stop := context.WithCancel(context.Background())
	q, err := startQueue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		ingest("test", "", []byte(strings.TrimSpace(line(madeUpACARS, "MADE UP"))), q, q.add)
	}
	select {
	case <-f.requests:
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was sent")
	}
	return q, stop, cancelWork, path, f, release
}

func processedRows(t *testing.T, path string) (processed []bool) {
	t.Helper()
	openDB(t, path)
	if err := db.Model(&ACARSMessage{}).Order("id").Pluck("processed", &processed).Error; err != nil {
		t.Fatal(err)
	}
	return processed
}

// A stop lets the message in flight finish, takes no other, and closes the
// database, which nothing writes to afterwards.
func TestShutdownFinishesWorkInFlight(t *testing.T) {
	q, stop, cancelWork, path, f, release := startSending(t)
	stop()
	go func() {
		time.Sleep(100 * time.Millisecond)
		close(release)
	}()
	if err := q.shutdown(cancelWork, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	var one int
	if err := db.Raw("SELECT 1").Scan(&one).Error; err == nil {
		t.Error("the database is still open")
	}
	logs := captureLogs(t)
	ingest("stdin", "", []byte(strings.TrimSpace(line(madeUpACARS, "TOO LATE"))), q, q.addWait)
	if strings.Contains(logs.String(), "unable to save") {
		t.Error("wrote after closing")
	}
	if n := len(f.all()); n != 1 {
		t.Errorf("%d sends, want 1", n)
	}
	if got := processedRows(t, path); len(got) != 2 || !got[0] || got[1] {
		t.Errorf("processed = %v", got)
	}
}

// Work that takes longer than the limit is cancelled and stays unprocessed.
func TestShutdownCancelsSlowWork(t *testing.T) {
	q, stop, cancelWork, path, _, release := startSending(t)
	defer close(release)
	stop()
	start := time.Now()
	if err := q.shutdown(cancelWork, 100*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("took %s", took)
	}
	if got := processedRows(t, path); len(got) != 2 || got[0] || got[1] {
		t.Errorf("processed = %v", got)
	}
}

// A save that hangs, as on a frozen database server, does not hold up a stop
// for ever, and the database is not closed under it.
func TestShutdownDoesNotWaitForAHungSave(t *testing.T) {
	newTestDB(t)
	entered, release := make(chan struct{}), make(chan struct{})
	err := db.Callback().Create().Before("gorm:create").Register("test:hang", func(*gorm.DB) {
		close(entered)
		<-release
	})
	if err != nil {
		t.Fatal(err)
	}
	q := newMessageQueue(1)
	saved := make(chan struct{})
	go func() {
		defer close(saved)
		q.save(&ACARSMessage{MessageText: "made up"})
	}()
	<-entered
	stopped := make(chan error, 1)
	go func() { stopped <- q.shutdown(func() {}, time.Second) }()
	select {
	case err = <-stopped:
		if err == nil {
			t.Error("no error for the save left behind")
		}
		close(release)
		<-saved
		// The save held the only connection until now.
		var one int
		if err := db.Raw("SELECT 1").Scan(&one).Error; err != nil {
			t.Errorf("the database was closed: %v", err)
		}
	case <-time.After(cancelGrace + 5*time.Second):
		t.Error("still waiting")
		close(release)
		<-saved
		t.Log(<-stopped)
	}
}

// A source waiting for room in the queue does not hold up a stop.
func TestStopEndsWaitForRoom(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	q := newMessageQueue(1)
	q.stopping = ctx.Done()
	q.addWait(APMessageQeueueItem{})
	stop()
	done := make(chan struct{})
	go func() {
		q.addWait(APMessageQeueueItem{})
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
	err := run(ctx, func() (func(), error) {
		time.AfterFunc(50*time.Millisecond, stop)
		return func() { shut = true }, nil
	})
	if err != nil || !shut {
		t.Errorf("error %v, shut down %t", err, shut)
	}
}
