package app_test

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

const (
	madeUpACARS = `{"timestamp":1760000000,"label":"H1","block_id":"3","tail":"N00001","flight":"XX0001","msgno":"M01A","text":"%s"}`
	madeUpVDLM2 = `{"vdl2":{"avlc":{"acars":{"reg":"N00002","label":"H1","blk_id":"3","msg_text":"%s"}}}}`
)

func line(format, text string) string { return strings.Replace(format, "%s", text, 1) + "\n" }

// runReader starts a TCP reader and stops it, waiting, when the test ends.
func runReader(t *testing.T, address string) chan core.APMessageQeueueItem {
	t.Helper()
	q := app.NewMessageQueue(10)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.ReadTCP(ctx, "test", address, func(l []byte) { app.Ingest("test", "", l, q, q.Add) })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the reader did not stop on cancel")
		}
	})
	return q.Messages
}

func nextText(t *testing.T, queue chan core.APMessageQeueueItem) string {
	t.Helper()
	select {
	case m := <-queue:
		return core.GetAPMessageCommonFieldAsString(m.APMessage, "MessageText")
	case <-time.After(20 * time.Second):
		t.Fatal("no message")
		return ""
	}
}

func listen(t *testing.T, address string) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

// A bad or overlong line is skipped on the same connection, and the reader
// reconnects when the connection ends.
func TestTCPReaderSkipsBadLinesAndReconnects(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	l := listen(t, "127.0.0.1:0")
	closed := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		_, _ = io.WriteString(c, "not json\n\n{}\n"+
			line(madeUpACARS, strings.Repeat("A", app.MaxLineBytes))+
			line(madeUpACARS, "FIRST"))
		// The reader must close its side once this side is closed.
		_ = c.(*net.TCPConn).CloseWrite()
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		_, err = c.Read(make([]byte, 1))
		closed <- err
		c2, err := l.Accept()
		if err != nil {
			return
		}
		_, _ = io.WriteString(c2, line(madeUpVDLM2, "SECOND"))
	}()
	before := app.BadLines.Load()
	queue := runReader(t, l.Addr().String())
	for _, want := range []string{"FIRST", "SECOND"} {
		if got := nextText(t, queue); got != want {
			t.Errorf("got %.20q, want %q", got, want)
		}
	}
	if got := app.BadLines.Load() - before; got != 3 {
		t.Errorf("bad lines = %d, want 3", got)
	}
	if err := <-closed; !errors.Is(err, io.EOF) {
		t.Errorf("the first socket was not closed: %v", err)
	}
}

// Nothing listening at start must not end the reader (B1).
func TestTCPReaderRetriesFailedDial(t *testing.T) {
	// Out here, as the bubble's clock stands still while a real listener waits.
	late := make(chan net.Listener, 1)
	served := make(chan struct{})
	go func() {
		defer close(served)
		for l := range late {
			if c, err := l.Accept(); err == nil {
				_, _ = io.WriteString(c, line(madeUpVDLM2, "LATE"))
				_ = c.Close()
			}
		}
	}()
	defer func() { close(late); <-served }()
	testutil.Bubble(t, func(t *testing.T) { retriesFailedDial(t, late) })
}

func retriesFailedDial(t *testing.T, late chan<- net.Listener) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	l := listen(t, "127.0.0.1:0")
	address := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	queue := runReader(t, address)
	time.Sleep(3 * time.Minute)
	late <- listen(t, address)
	if got := nextText(t, queue); got != "LATE" {
		t.Errorf("got %q", got)
	}
}

// Every socket is dialled with a timeout and keepalive (B45).
func TestDialerHasTimeoutAndKeepalive(t *testing.T) {
	if core.Dialer.Timeout != 10*time.Second || core.Dialer.KeepAlive <= 0 {
		t.Errorf("dialer = %+v", core.Dialer)
	}
}

// readLines gives the lengths of the lines ReadLines hands on.
func readLines(t *testing.T, input io.Reader) (lengths []int) {
	t.Helper()
	if err := app.ReadLines("test", input, func(line []byte) { lengths = append(lengths, len(line)) }); err != nil {
		t.Fatal(err)
	}
	return lengths
}

// A line in the queue takes about three times its length.
func TestTheLongestLineIs64KiB(t *testing.T) {
	testutil.ResetStats(t)
	logs := captureLog(t)
	const most = 64 << 10
	input := strings.Repeat("A", most) + "\r\n" + strings.Repeat("B", most+1) + "\n" + "C\n"
	if got := readLines(t, strings.NewReader(input)); !slices.Equal(got, []int{most, 1}) {
		t.Errorf("lines of %d bytes were read, want %d and 1", got, most)
	}
	if logs.Count("longer than 64 KiB") != 1 || app.BadLines.Load() != 1 {
		t.Errorf("logged %q", logs.messages)
	}
}

// A sender that never ends its line does not fill the memory, whatever it sends.
func TestALineOfCarriageReturnsEnds(t *testing.T) {
	testutil.ResetStats(t)
	input := strings.Repeat("\r", 2*app.MaxLineBytes) + "\n" + "C\n"
	if got := readLines(t, strings.NewReader(input)); !slices.Equal(got, []int{1}) {
		t.Errorf("lines of %d bytes were read, want 1", got)
	}
	if n := app.BadLines.Load(); n != 1 {
		t.Errorf("%d lines were skipped as too long, want 1", n)
	}
}

// loaded is a function that has loaded what already.
func loaded[T any](what T) func() (T, error) { return func() (T, error) { return what, nil } }

// panicOn makes the decoder panic on a message with that text, as a fault in it
// or in its engine would.
func panicOn(t *testing.T, text string) {
	t.Helper()
	decoder, err := core.NewAirframesDecoder(`function decodeMessage(label, text) { if (text == made_up) fault(); return "{}" }`)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]any{"made_up": text, "fault": func() { panic("made-up fault") }} {
		if err := decoder.Vm.Set(name, value); err != nil {
			t.Fatal(err)
		}
	}
	old := core.Airframes
	core.Airframes = loaded(decoder)
	t.Cleanup(func() { core.Airframes = old })
}

// A line that panics is skipped, whether it is delivered at once or after the
// wait for its longest copy, and the lines after it arrive.
func TestALineThatPanicsIsSkipped(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	testutil.ResetStats(t)
	panicOn(t, "FAULT")
	logs := captureLog(t)
	q := app.NewMessageQueue(10)
	read := func(text string, enqueue func(core.APMessageQeueueItem)) {
		app.Ingest("test", "", []byte(strings.TrimSpace(line(madeUpACARS, text))), q, enqueue)
	}
	read("FAULT", q.Add)
	read("GOOD", q.Add)
	if got := nextText(t, q.Messages); got != "GOOD" {
		t.Errorf("got %q", got)
	}
	if n := app.BadLines.Load(); n != 1 {
		t.Errorf("%d lines skipped, want 1", n)
	}
	if logs.Count("made-up fault") != 1 || logs.Count("source_reader.go") != 1 {
		t.Errorf("logged %q, want the panic and where it was", logs.messages)
	}

	core.Settings.ACARSHub.Intake.WaitForLongestSeconds = 1
	read("HELD", func(core.APMessageQeueueItem) { panic("made-up fault later") })
	waitFor(t, "the held line", func() bool { return app.BadLines.Load() == 2 })
}

// A saved message that panics ended the program at every start, which only a
// change to the database by hand could mend.
func TestASavedMessageThatPanicsIsSkipped(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	testutil.ResetStats(t)
	core.Settings.Database.Enabled = true
	panicOn(t, "FAULT")
	captureLog(t)
	var refs []core.RowRef
	for _, text := range []string{"FAULT", "GOOD"} {
		m := testutil.DecodeACARS(t, strings.TrimSpace(line(madeUpACARS, text)))
		if err := core.DB.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
		refs = append(refs, m.Row().Ref)
	}
	q := app.NewMessageQueue(10)
	q.Later(refs...)
	ctx, cancel := context.WithCancel(context.Background())
	go q.Feed(ctx)
	defer func() { cancel(); <-q.Fed }()
	if got := nextText(t, q.Messages); got != "GOOD" {
		t.Errorf("got %q", got)
	}
	if n := app.Panics.Load(); n != 1 {
		t.Errorf("%d panics counted, want 1", n)
	}
	var kept core.ACARSMessage
	if err := core.DB.First(&kept, refs[0].ID).Error; err != nil {
		t.Fatal(err)
	}
	if !kept.Processed || kept.MessageText != "FAULT" {
		t.Errorf("processed %t with text %q, want it kept and done", kept.Processed, kept.MessageText)
	}
	if left, err := app.Backlog(); err != nil || len(left) != 1 || left[0] != refs[1] {
		t.Errorf("left for the next start: %v, %v", left, err)
	}
}

// A decoder with the wrong output, or a stranger, wrote a line to the log for
// every line it sent, 75 times as long. The log has the first, then one a minute
// at most. The count stays exact.
func TestSkippedLinesAreLoggedOnceAMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		testutil.ResetStats(t)
		logs := captureLog(t)
		q := app.NewMessageQueue(1)
		bad := func(source string) {
			if err := app.ReadLines(source, strings.NewReader(strings.Repeat("x\n", 1000)), func(line []byte) {
				app.Ingest(source, "", line, q, q.Add)
			}); err != nil {
				t.Fatal(err)
			}
		}
		bad("one")
		bad("two")
		time.Sleep(time.Minute - time.Second)
		bad("one")
		for source, want := range map[string]int{"one": 1, "two": 1} {
			if got := logs.Count("skipped a line from " + source); got != want {
				t.Errorf("%d lines about %s, want %d", got, source, want)
			}
		}
		time.Sleep(time.Second)
		bad("one")
		if logs.Count("(3001 skipped so far)") != 1 || logs.Count("skipped a line") != 3 {
			t.Errorf("a minute later: %q", logs.messages)
		}
		if n := app.BadLines.Load(); n != 4000 {
			t.Errorf("%d counted, want 4000", n)
		}
		// Another run says it anew.
		app.ResetRunCounters()
		bad("one")
		if logs.Count("(1 skipped so far)") != 2 {
			t.Errorf("in another run: %q", logs.messages)
		}
	})
}
