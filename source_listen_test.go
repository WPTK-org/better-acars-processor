package main

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// freePort finds a port nothing listens on.
func freePort(t *testing.T, network string) int {
	t.Helper()
	if network == "udp" {
		c, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		return c.LocalAddr().(*net.UDPAddr).Port
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

// subscribe starts the sources of c and stops them, waiting, when the test ends.
func subscribe(t *testing.T, c Config) *messageQueue {
	t.Helper()
	useConfig(t, c)
	newTestDB(t)
	q := newMessageQueue(20)
	ctx, cancel := context.WithCancel(context.Background())
	SubscribeToACARSHub(ctx, q)
	t.Cleanup(func() {
		cancel()
		done := make(chan struct{})
		go func() {
			q.running.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the sources did not stop on cancel")
		}
	})
	return q
}

// sendUDP sends the datagram until a message arrives: the listener may not be
// up yet.
func sendUDP(t *testing.T, address, datagram string, queue chan APMessageQeueueItem) APMessageQeueueItem {
	t.Helper()
	c, err := net.Dial("udp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	for range 100 {
		// An error here is the refusal of an earlier datagram.
		_, _ = c.Write([]byte(datagram))
		select {
		case m := <-queue:
			return m
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Fatal("no message")
	return APMessageQeueueItem{}
}

func TestUDPListenerReadsALargeDatagramWhole(t *testing.T) {
	port := freePort(t, "udp")
	var c Config
	// No Host: listen on every address.
	c.ACARSProcessorSettings.ACARSHub.ACARS.Transport = transportUDPListen
	c.ACARSProcessorSettings.ACARSHub.ACARS.Port = port
	q := subscribe(t, c)
	// The most IPv4 can carry is 65,507 bytes.
	long := strings.Repeat("A", 65507-len(line(madeUpACARS, "")))
	datagram := line(madeUpACARS, long)
	got := sendUDP(t, HostPort("127.0.0.1", port), datagram, q.messages)
	if text := GetAPMessageCommonFieldAsString(got.APMessage, "MessageText"); text != long {
		t.Errorf("got %d characters, want %d", len(text), len(long))
	}
}

// A datagram may hold several lines, and a VDLM2 message is told by its shape.
func TestUDPListenerReadsEveryLine(t *testing.T) {
	port := freePort(t, "udp")
	var c Config
	c.ACARSProcessorSettings.ACARSHub.VDLM2.Transport = transportUDPListen
	c.ACARSProcessorSettings.ACARSHub.VDLM2.Host = "127.0.0.1"
	c.ACARSProcessorSettings.ACARSHub.VDLM2.Port = port
	q := subscribe(t, c)
	first := sendUDP(t, HostPort("127.0.0.1", port), line(madeUpVDLM2, "FIRST")+line(madeUpACARS, "SECOND"), q.messages)
	if got := GetAPMessageCommonFieldAsString(first.APMessage, "MessageText"); got != "FIRST" {
		t.Errorf("first = %q", got)
	}
	if got := nextText(t, q.messages); got != "SECOND" {
		t.Errorf("second = %q", got)
	}
}

func TestTCPListenerTakesSeveralSenders(t *testing.T) {
	port := freePort(t, "tcp")
	var c Config
	c.ACARSProcessorSettings.ACARSHub.ACARS.Transport = transportTCPListen
	c.ACARSProcessorSettings.ACARSHub.ACARS.Host = "127.0.0.1"
	c.ACARSProcessorSettings.ACARSHub.ACARS.Port = port
	var senders []net.Conn
	// Registered first, so it runs after the listener has stopped, which it
	// must do while the senders are still connected.
	t.Cleanup(func() {
		for _, s := range senders {
			_ = s.Close()
		}
	})
	q := subscribe(t, c)
	for _, text := range []string{"FIRST", "SECOND"} {
		var s net.Conn
		var err error
		for range 100 {
			if s, err = net.Dial("tcp", HostPort("127.0.0.1", port)); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if err != nil {
			t.Fatal(err)
		}
		senders = append(senders, s)
		// The connections stay open: both are served at once.
		if _, err := io.WriteString(s, line(madeUpACARS, text)); err != nil {
			t.Fatal(err)
		}
		if got := nextText(t, q.messages); got != text {
			t.Errorf("got %q, want %q", got, text)
		}
	}
}

func TestTransportIsChecked(t *testing.T) {
	for name, tc := range map[string]struct {
		host, transport string
		port            int
		want            string
	}{
		"unknown":               {"a", "zmq", 1, "Transport"},
		"listen without a port": {"", transportUDPListen, 0, "Port"},
		"listen with a host":    {"0.0.0.0", transportTCPListen, 0, "Port"},
		"listen":                {"", transportUDPListen, 5550, ""},
		"connect":               {"a", transportTCP, 0, ""},
		"unset":                 {"", "", 0, ""},
	} {
		for _, kind := range []string{"ACARS", "VDLM2"} {
			var s ACARSProcessorSettings
			conn := ACARSJSONConnection{Host: tc.host, Transport: tc.transport}
			if kind == "ACARS" {
				s.ACARSHub.ACARS = ACARSConnectionConfig{ACARSJSONConnection: conn, Port: tc.port}
			} else {
				s.ACARSHub.VDLM2 = VDLM2ConnectionConfig{ACARSJSONConnection: conn, Port: tc.port}
			}
			err := checkSettings(s)
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("%s, %s: %v", kind, name, err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), "ACARSHub."+kind+"."+tc.want)):
				t.Errorf("%s, %s: %v, want an error about %s", kind, name, err, tc.want)
			}
		}
	}
}
