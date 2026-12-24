package app_test

import (
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// queued is a program with one message in a send that does not end until release
// is called, and waiting more in the queue behind it.
func queued(t *testing.T, database string, waiting int) (a *applyEnv, hook *testutil.FakeServer, release func()) {
	t.Helper()
	hook = testutil.NewFakeServer(t)
	held := make(chan struct{})
	hook.Respond = func(http.ResponseWriter, *http.Request) { <-held }
	a = newApplyEnv(t, "ACARSProcessorSettings: {LogLevel: warn, Database: "+database+"}\nSteps:\n"+
		"  - Send: {Webhook: {URL: "+hook.URL+", Method: POST, PayloadGoTemplate: x}}\n")
	end := sync.OnceFunc(func() { close(held) })
	t.Cleanup(end) // before the run is stopped, which waits for the send
	a.ok(setDebug)
	q := a.e.host.Run().Queue
	for i := range waiting + 1 {
		app.Ingest("test", "", []byte(strings.TrimSpace(line(madeUpACARS, fmt.Sprintf("MADE UP %d", i)))), q, q.Add)
	}
	waitFor(t, "the first send", func() bool { return len(hook.All()) == 1 })
	release = func() {
		// Once the run is told to stop, the worker takes no more.
		<-q.Stopping
		end()
	}
	return a, hook, release
}

// With the database off, the messages that wait for a worker are lost with the
// run: an Apply asks first, and says how many were dropped.
func TestApplyAsksBeforeItDropsTheQueue(t *testing.T) {
	a, _, release := queued(t, "{Enabled: false}", 3)
	w := a.apply("")
	if body := decode(t, w.Body); w.Code != http.StatusConflict || body["error"] != "waiting" || number(body["count"]) != 3 {
		t.Fatalf("status %d, %v", w.Code, body)
	}
	logs := captureLog(t)
	wantStatus(t, a.apply(`,"dropWaiting":true`), http.StatusAccepted)
	release()
	job := a.job()
	if lines := toStrings(job["lines"].([]any)); job["state"] != "done" || !slices.Contains(lines, "3 queued messages were dropped.") {
		t.Errorf("job = %v", job)
	}
	if n := logs.Count("dropped 3 messages that waited for their turn"); n != 1 {
		t.Errorf("the log says so %d times: %q", n, logs.Messages())
	}
}

// With a database they are there for the next run, so nothing is asked or lost.
func TestApplyKeepsAQueueThatIsSaved(t *testing.T) {
	a, hook, release := queued(t, `{Enabled: true, SQLiteDatabasePath: "`+filepath.ToSlash(filepath.Join(t.TempDir(), "q.db"))+`"}`, 3)
	wantStatus(t, a.apply(""), http.StatusAccepted)
	release()
	if job := a.job(); job["state"] != "done" || len(job["lines"].([]any)) != 0 {
		t.Errorf("job = %v", job)
	}
	waitFor(t, "the others to be sent", func() bool { return len(hook.All()) == 4 })
}
