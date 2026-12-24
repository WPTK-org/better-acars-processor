package app_test

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	log "github.com/sirupsen/logrus"
)

func TestWaitForLongest(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	core.Settings.ACARSHub.Intake.WaitForLongestSeconds = 1
	core.Settings.Database.Enabled = true
	q := app.NewMessageQueue(10)
	send := func(line string) { app.Ingest("test", "", []byte(line), q, q.Add) }

	send(`{"tail":"N999ZZ","label":"81","msgno":"M01A","text":"MADE UP"}`)
	send(`{"tail":"N999ZZ","label":"81","msgno":"M01A","text":"MADE UP MESSAGE"}`)
	send(`{"tail":"N999ZZ","label":"81","msgno":"M01A","text":"MADE"}`)
	if len(q.Messages) != 0 {
		t.Fatalf("%d queued before the wait ended", len(q.Messages))
	}
	if got := nextText(t, q.Messages); got != "MADE UP MESSAGE" || len(q.Messages) != 0 {
		t.Errorf("%q and %d more", got, len(q.Messages))
	}

	// Another block, a status, or no message number: nothing to wait for.
	send(`{"tail":"N999ZZ","label":"81","msgno":"M01A","assstat":"complete","text":"WHOLE"}`)
	send(`{"tail":"N999ZZ","label":"81","text":"NO NUMBER"}`)
	if len(q.Messages) != 2 {
		t.Fatalf("%d queued, want 2", len(q.Messages))
	}
	<-q.Messages
	<-q.Messages

	// The end of a message that comes again after the joined copy waits with it.
	joined := strings.Repeat("MADE UP ", 40)
	last := func(text string) string {
		return `{"vdl2":{"avlc":{"src":{"addr":"ABC123","type":"Aircraft"},"acars":{"reg":".N999ZZ","label":"81","msg_num":"M03","msg_num_seq":"B","more":false,"msg_text":"` + text + `"}}}}`
	}
	send(last(joined))
	send(last("MADE UP"))
	if got := nextText(t, q.Messages); got != strings.TrimSpace(joined) || len(q.Messages) != 0 {
		t.Errorf("%q and %d more", got, len(q.Messages))
	}

	// Stopping does not lose what is held.
	send(`{"tail":"N999ZZ","label":"81","msgno":"M02A","text":"HELD"}`)
	send(`{"tail":"N999ZZ","label":"81","msgno":"M02B","text":"ALSO HELD"}`)
	q.Hold.Flush()
	var rows int64
	if err := core.DB.Model(&core.ACARSMessage{}).Where("message_text = ? OR message_text = ?", "HELD", "ALSO HELD").Count(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if rows != 2 || len(q.Messages) != 2 {
		t.Errorf("%d rows, %d queued", rows, len(q.Messages))
	}
}

// After a flush nothing is held: there is nobody left to let it go.
func TestHoldAfterFlush(t *testing.T) {
	var h app.LongestHold
	h.Flush()
	delivered := false
	h.Add("made up", 1, time.Hour, func() { delivered = true })
	if !delivered {
		t.Error("held after the flush")
	}
}

// A block being delivered as its wait ends is in no list, so flush has to wait
// for it.
func TestFlushWaitsForRelease(t *testing.T) {
	testutil.Bubble(t, func(t *testing.T) {
		var h app.LongestHold
		started, finish, flushed := make(chan struct{}), make(chan struct{}), make(chan struct{})
		h.Add("made up", 1, time.Second, func() {
			close(started)
			<-finish
		})
		<-started
		go func() {
			h.Flush()
			close(flushed)
		}()
		synctest.Wait()
		select {
		case <-flushed:
			t.Error("flush did not wait for the delivery")
		default:
		}
		close(finish)
		<-flushed
	})
}

// What is held is saved at once when the program stops, not after what is still
// running has ended, which may take longer than the program is given.
func TestShutdownFlushesFirst(t *testing.T) {
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{Database: core.ACARSProcessorDatabaseConfig{Enabled: true}}})
	testutil.NewTestDB(t)
	q := app.NewMessageQueue(10)
	finish := make(chan struct{})
	q.Running.Go(func() { <-finish })
	saved := make(chan struct{})
	q.Hold.Add("made up", 1, time.Hour, func() { close(saved) })
	stopped := make(chan error)
	go func() { stopped <- q.Shutdown(func() {}, time.Minute) }()
	select {
	case <-saved:
	case <-time.After(5 * time.Second):
		t.Error("not flushed while work was still running")
	}
	close(finish)
	if err := <-stopped; err != nil {
		t.Error(err)
	}
}

// Without an enabled database a held message cannot wait for the next start,
// and the log says it is lost.
func TestShutdownLogsLostHeldMessages(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	var logged bytes.Buffer
	out := log.StandardLogger().Out
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(out) })
	q := app.NewMessageQueue(10)
	q.Hold.Add("made up", 1, time.Hour, func() { q.Add(core.APMessageQeueueItem{Message: &core.ACARSMessage{}}) })
	if err := q.Shutdown(func() {}, time.Minute); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logged.String(), "dropped 1 messages that waited for their turn") {
		t.Errorf("log: %s", logged.String())
	}
}

// A hold on a clock of its own releases by that clock only, oldest first, and a
// flush delivers in the order the blocks came.
func TestHoldOnItsOwnClock(t *testing.T) {
	testutil.Bubble(t, holdOnItsOwnClock)
}

func holdOnItsOwnClock(t *testing.T) {
	var h app.LongestHold
	at := time.Unix(1600000000, 0)
	h.SetClock(func() time.Time { return at })
	var got []string
	add := func(block string, length int, wait time.Duration) {
		h.Add(block, length, wait, func() { got = append(got, block) })
	}
	add("b", 1, 10*time.Second)
	at = at.Add(time.Second)
	add("a", 1, 5*time.Second)
	add("c", 1, time.Hour)
	if h.Len() != 3 {
		t.Fatalf("%d held", h.Len())
	}
	// Nothing is released by waiting.
	time.Sleep(24 * time.Hour)
	synctest.Wait()
	if len(got) != 0 {
		t.Errorf("released by the wrong clock: %v", got)
	}
	h.ReleaseDue(at.Add(4 * time.Second))
	if len(got) != 0 {
		t.Errorf("released early: %v", got)
	}
	h.ReleaseDue(at.Add(9 * time.Second))
	if strings.Join(got, "") != "ab" || h.Len() != 1 {
		t.Errorf("released %v, %d left", got, h.Len())
	}
	if n := h.Flush(); n != 1 || strings.Join(got, "") != "abc" {
		t.Errorf("flush: %d, %v", n, got)
	}
}

// A flood of blocks filled the memory with ones that are not saved yet. Past
// 1,000 the oldest goes on, so that none is lost.
func TestTheHoldIsBounded(t *testing.T) {
	testutil.ResetStats(t)
	logs := captureLog(t)
	var h app.LongestHold
	var got []int
	const most = 1000
	for i := range most + 3 {
		h.Add(strconv.Itoa(i), 1, time.Hour, func() { got = append(got, i) })
	}
	if !slices.Equal(got, []int{0, 1, 2}) || h.Len() != most {
		t.Errorf("%v went on and %d are held, want the oldest three and %d", got, h.Len(), most)
	}
	if logs.Count("(1 so far)") != 1 || len(logs.messages) != 1 {
		t.Errorf("logged %q", logs.messages)
	}
	if n := h.Flush(); n != most || len(got) != most+3 || !slices.IsSorted(got) {
		t.Errorf("the flush says %d, and %d went on in all, sorted %t", n, len(got), slices.IsSorted(got))
	}
}
