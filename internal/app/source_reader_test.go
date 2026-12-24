package app_test

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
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
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	l := listen(t, "127.0.0.1:0")
	address := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	queue := runReader(t, address)
	time.Sleep(3 * time.Second)
	l = listen(t, address)
	go func() {
		c, err := l.Accept()
		if err == nil {
			_, _ = io.WriteString(c, line(madeUpVDLM2, "LATE"))
		}
	}()
	if got := nextText(t, queue); got != "LATE" {
		t.Errorf("got %q", got)
	}
}

// Cancelling must not wait for a dial that hangs, and every socket is dialled
// with a timeout and keepalive (B45).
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

// The longest of 128,885 real lines had 10,143 bytes. A line in the queue takes
// about three times its length.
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
