package main

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

const (
	madeUpACARS = `{"timestamp":1760000000,"label":"H1","block_id":"3","tail":"N00001","flight":"XX0001","msgno":"M01A","text":"%s"}`
	madeUpVDLM2 = `{"vdl2":{"avlc":{"acars":{"reg":"N00002","label":"H1","blk_id":"3","msg_text":"%s"}}}}`
)

func line(format, text string) string { return strings.Replace(format, "%s", text, 1) + "\n" }

// runReader starts a TCP reader and stops it, waiting, when the test ends.
func runReader(t *testing.T, address string) chan APMessageQeueueItem {
	t.Helper()
	q := newMessageQueue(10)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		readTCP(ctx, "test", address, func(l []byte) { ingest("test", "", l, q, q.add) })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the reader did not stop on cancel")
		}
	})
	return q.messages
}

func nextText(t *testing.T, queue chan APMessageQeueueItem) string {
	t.Helper()
	select {
	case m := <-queue:
		return GetAPMessageCommonFieldAsString(m.APMessage, "MessageText")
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
	useConfig(t, Config{})
	newTestDB(t)
	l := listen(t, "127.0.0.1:0")
	closed := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		_, _ = io.WriteString(c, "not json\n\n{}\n"+
			line(madeUpACARS, strings.Repeat("A", maxLineBytes))+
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
	before := badLines.Load()
	queue := runReader(t, l.Addr().String())
	for _, want := range []string{"FIRST", "SECOND"} {
		if got := nextText(t, queue); got != want {
			t.Errorf("got %.20q, want %q", got, want)
		}
	}
	if got := badLines.Load() - before; got != 3 {
		t.Errorf("bad lines = %d, want 3", got)
	}
	if err := <-closed; !errors.Is(err, io.EOF) {
		t.Errorf("the first socket was not closed: %v", err)
	}
}

// Nothing listening at start must not end the reader (B1).
func TestTCPReaderRetriesFailedDial(t *testing.T) {
	useConfig(t, Config{})
	newTestDB(t)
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
	if dialer.Timeout != 10*time.Second || dialer.KeepAlive <= 0 {
		t.Errorf("dialer = %+v", dialer)
	}
}
