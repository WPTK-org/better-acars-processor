package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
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

// Every connection runs beside ACARS and VDLM2, and its messages carry its tag
// into the database. The sender cannot set the tag.
func TestAdditionalConnectionsTagTheirMessages(t *testing.T) {
	acars, imsl, irdm := freePort(t, "udp"), freePort(t, "udp"), freePort(t, "udp")
	listener := func() ACARSJSONConnection {
		return ACARSJSONConnection{Host: "127.0.0.1", Transport: transportUDPListen}
	}
	var c Config
	hub := &c.ACARSProcessorSettings.ACARSHub
	hub.ACARS = ACARSConnectionConfig{ACARSJSONConnection: listener(), Port: acars}
	hub.Additional = []AdditionalConnectionConfig{
		{Tag: "IMSL", ACARSJSONConnection: listener(), Port: imsl},
		{Tag: "IRDM", ACARSJSONConnection: listener(), Port: irdm},
	}
	q := subscribe(t, c)
	field := ACARSProcessorPrefix + "SourceTag"
	spoofed := `{"label":"H1","text":"MADE UP","SourceTag":"SPOOF","source_tag":"SPOOF"}`
	// The ACARS connection's messages have no such field.
	for port, want := range map[int]any{acars: nil, imsl: "IMSL", irdm: "IRDM"} {
		got := sendUDP(t, HostPort("127.0.0.1", port), spoofed, q.messages)
		if got.APMessage[field] != want {
			t.Errorf("tag = %v, want %v", got.APMessage[field], want)
		}
		saved, err := loadSaved(got.Message.row().ref)
		if err != nil {
			t.Fatal(err)
		}
		if saved.APMessage[field] != want {
			t.Errorf("saved tag = %v, want %v", saved.APMessage[field], want)
		}
		// Datagrams sent again while the listener started.
		for len(q.messages) > 0 {
			<-q.messages
		}
	}
}

func TestAdditionalConnectionsAreChecked(t *testing.T) {
	for name, tc := range map[string]struct {
		connection AdditionalConnectionConfig
		want       string
	}{
		"complete":   {AdditionalConnectionConfig{Tag: "IMSL", ACARSJSONConnection: ACARSJSONConnection{Host: "a"}, Port: 15557}, ""},
		"listener":   {AdditionalConnectionConfig{Tag: "IMSL", ACARSJSONConnection: ACARSJSONConnection{Transport: transportUDPListen}, Port: 5557}, ""},
		"no tag":     {AdditionalConnectionConfig{ACARSJSONConnection: ACARSJSONConnection{Host: "a"}, Port: 15557}, "Tag"},
		"no port":    {AdditionalConnectionConfig{Tag: "IMSL", ACARSJSONConnection: ACARSJSONConnection{Host: "a"}}, "Port"},
		"no host":    {AdditionalConnectionConfig{Tag: "IMSL", Port: 15557}, "Host"},
		"port range": {AdditionalConnectionConfig{Tag: "IMSL", ACARSJSONConnection: ACARSJSONConnection{Host: "a"}, Port: 70000}, "Port"},
		"transport":  {AdditionalConnectionConfig{Tag: "IMSL", ACARSJSONConnection: ACARSJSONConnection{Host: "a", Transport: "zmq"}, Port: 1}, "Transport"},
	} {
		var s ACARSProcessorSettings
		s.ACARSHub.Additional = []AdditionalConnectionConfig{tc.connection}
		err := checkSettings(s)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), "ACARSHub.Additional[0]."+tc.want)):
			t.Errorf("%s: %v, want an error about %s", name, err, tc.want)
		}
	}
}

// serve runs serveSenders on l until the test ends and gives the messages.
func serve(t *testing.T, l net.Listener) chan string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	got, done := make(chan string, 20), make(chan struct{})
	go func() {
		defer close(done)
		_, _ = serveSenders(ctx, "acars", l, func(b []byte) { got <- string(b) })
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return got
}

func localListener(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// send connects if c is nil, writes text and waits for it to arrive.
func sendLines(t *testing.T, c net.Conn, address, text string, got chan string) net.Conn {
	t.Helper()
	if c == nil {
		var err error
		if c, err = net.Dial("tcp", address); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
	}
	if _, err := io.WriteString(c, text+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case line := <-got:
		if line != text {
			t.Fatalf("got %q, want %q", line, text)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("%q did not arrive", text)
	}
	return c
}

// closedByPeer tells whether the other end closes c soon.
func closedByPeer(c net.Conn) bool {
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err := c.Read(make([]byte, 1))
	return err != nil && !errors.Is(err, os.ErrDeadlineExceeded)
}

func TestTCPListenerCapsSenders(t *testing.T) {
	old := maxSenders
	t.Cleanup(func() { maxSenders = old })
	maxSenders = 2
	l := localListener(t)
	got := serve(t, l)
	address := l.Addr().String()
	first := sendLines(t, nil, address, "one", got)
	sendLines(t, nil, address, "two", got)
	extra, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = extra.Close() }()
	if !closedByPeer(extra) {
		t.Error("a sender over the limit was kept")
	}
	// A sender that leaves frees its place.
	_ = first.Close()
	for range 100 {
		c, err := net.Dial("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_, _ = io.WriteString(c, "three\n")
		select {
		case <-got:
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Error("no place was freed")
}

func TestTCPListenerDropsOnlySilentSenders(t *testing.T) {
	old := senderIdleTimeout
	t.Cleanup(func() { senderIdleTimeout = old })
	senderIdleTimeout = time.Second
	l := localListener(t)
	got := serve(t, l)
	silent, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silent.Close() }()
	busy := sendLines(t, nil, l.Addr().String(), "first", got)
	for range 8 {
		time.Sleep(200 * time.Millisecond)
		sendLines(t, busy, "", "again", got)
	}
	if !closedByPeer(silent) {
		t.Error("a silent sender was kept")
	}
}

// flakyListener fails its second and third Accept.
type flakyListener struct {
	net.Listener
	calls int
}

func (l *flakyListener) Accept() (net.Conn, error) {
	l.calls++
	if l.calls == 2 || l.calls == 3 {
		return nil, errors.New("accept: too many open files")
	}
	return l.Listener.Accept()
}

func TestTCPListenerSurvivesAcceptErrors(t *testing.T) {
	l := localListener(t)
	got := serve(t, &flakyListener{Listener: l})
	first := sendLines(t, nil, l.Addr().String(), "one", got)
	sendLines(t, nil, l.Addr().String(), "two", got)
	sendLines(t, first, "", "three", got)
}

// -check must refuse a listen address that cannot be this machine's.
func TestListenHostIsChecked(t *testing.T) {
	for host, ok := range map[string]bool{
		"": true, "0.0.0.0": true, "127.0.0.1": true, "::": true, "[::1]": true,
		"fe80::1%eth0": true, "localhost": true,
		"acars_router": false, "example.com": false, "127.0.0.1:5550": false, "300.0.0.1": false,
	} {
		for _, transport := range []string{transportTCPListen, transportUDPListen} {
			var s ACARSProcessorSettings
			s.ACARSHub.ACARS = ACARSConnectionConfig{ACARSJSONConnection: ACARSJSONConnection{Host: host, Transport: transport}, Port: 5550}
			err := checkSettings(s)
			if ok && err != nil {
				t.Errorf("%q: %v", host, err)
			}
			if !ok && (err == nil || !strings.Contains(err.Error(), "ACARSHub.ACARS.Host")) {
				t.Errorf("%q: %v, want an error about Host", host, err)
			}
		}
	}
}

func TestDuplicateListenersAreRefused(t *testing.T) {
	connection := func(host, transport string) ACARSJSONConnection {
		return ACARSJSONConnection{Host: host, Transport: transport}
	}
	for name, tc := range map[string]struct {
		a, b ACARSJSONConnection
		port int
		ok   bool
	}{
		"same":                 {connection("", transportUDPListen), connection("", transportUDPListen), 5550, false},
		"every address":        {connection("", transportTCPListen), connection("127.0.0.1", transportTCPListen), 5550, false},
		"wildcard":             {connection("0.0.0.0", transportTCPListen), connection("::", transportTCPListen), 5550, false},
		"localhost":            {connection("localhost", transportUDPListen), connection("127.0.0.1", transportUDPListen), 5550, false},
		"another port":         {connection("", transportUDPListen), connection("", transportUDPListen), 5551, true},
		"another transport":    {connection("", transportUDPListen), connection("", transportTCPListen), 5550, true},
		"another address":      {connection("127.0.0.1", transportTCPListen), connection("192.0.2.1", transportTCPListen), 5550, true},
		"connecting, not both": {connection("a", transportTCP), connection("a", transportTCP), 5550, true},
	} {
		var s ACARSProcessorSettings
		s.ACARSHub.ACARS = ACARSConnectionConfig{ACARSJSONConnection: tc.a, Port: 5550}
		s.ACARSHub.Additional = []AdditionalConnectionConfig{{Tag: "IMSL", ACARSJSONConnection: tc.b, Port: tc.port}}
		err := checkSettings(s)
		if tc.ok && err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !tc.ok && (err == nil || !strings.Contains(err.Error(), "ACARSHub.Additional[0]")) {
			t.Errorf("%s: %v, want an error about the second one", name, err)
		}
	}
}

// A VDLM2 message carries no tag, which the user is told once.
func TestVDLM2OnATaggedConnectionIsWarnedAbout(t *testing.T) {
	useConfig(t, Config{})
	newTestDB(t)
	logs := captureLogs(t)
	q := newMessageQueue(5)
	for range 2 {
		ingest("MADEUPTAG", "MADEUPTAG", []byte(strings.TrimSpace(line(madeUpVDLM2, "TEXT"))), q, q.add)
	}
	if got := strings.Count(logs.String(), "SourceTag"); got != 1 {
		t.Errorf("%d warnings, want 1:\n%s", got, logs.String())
	}
	if len(q.messages) != 2 {
		t.Errorf("%d messages, want both kept", len(q.messages))
	}
}

// Health and counters are kept under a feed's name, so two feeds can't share one.
func TestFeedTagsAreUnique(t *testing.T) {
	connection := func(tag string) AdditionalConnectionConfig {
		return AdditionalConnectionConfig{Tag: tag, ACARSJSONConnection: ACARSJSONConnection{Host: "a"}, Port: 15557}
	}
	for _, tags := range [][]string{{"IMSL", "IMSL"}, {"IMSL", "imsl"}, {"acars"}, {"VDLM2"}} {
		var s ACARSProcessorSettings
		for _, tag := range tags {
			s.ACARSHub.Additional = append(s.ACARSHub.Additional, connection(tag))
		}
		if err := checkSettings(s); err == nil || !strings.Contains(err.Error(), ".Tag ") {
			t.Errorf("tags %v: %v, want an error about Tag", tags, err)
		}
	}
}
