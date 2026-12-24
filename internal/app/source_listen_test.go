package app_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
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
func subscribe(t *testing.T, c config.Config) *app.MessageQueue {
	t.Helper()
	testutil.UseConfig(t, c)
	testutil.NewTestDB(t)
	core.Settings.Database.Enabled = c.ACARSProcessorSettings.Database.Enabled
	q := app.NewMessageQueue(20)
	ctx, cancel := context.WithCancel(context.Background())
	app.SubscribeToACARSHub(ctx, q)
	t.Cleanup(func() {
		cancel()
		done := make(chan struct{})
		go func() {
			q.Running.Wait()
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
func sendUDP(t *testing.T, address, datagram string, queue chan core.APMessageQeueueItem) core.APMessageQeueueItem {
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
	return core.APMessageQeueueItem{}
}

func TestUDPListenerReadsALargeDatagramWhole(t *testing.T) {
	port := freePort(t, "udp")
	var c config.Config
	// No Host: listen on every address.
	c.ACARSProcessorSettings.ACARSHub.ACARS.Transport = core.TransportUDPListen
	c.ACARSProcessorSettings.ACARSHub.ACARS.Port = port
	q := subscribe(t, c)
	// The most IPv4 can carry is 65,507 bytes.
	long := strings.Repeat("A", 65507-len(line(madeUpACARS, "")))
	datagram := line(madeUpACARS, long)
	got := sendUDP(t, core.HostPort("127.0.0.1", port), datagram, q.Messages)
	if text := core.GetAPMessageCommonFieldAsString(got.APMessage, "MessageText"); text != long {
		t.Errorf("got %d characters, want %d", len(text), len(long))
	}
}

// A datagram may hold several lines, and a VDLM2 message is told by its shape.
func TestUDPListenerReadsEveryLine(t *testing.T) {
	port := freePort(t, "udp")
	var c config.Config
	c.ACARSProcessorSettings.ACARSHub.VDLM2.Transport = core.TransportUDPListen
	c.ACARSProcessorSettings.ACARSHub.VDLM2.Host = "127.0.0.1"
	c.ACARSProcessorSettings.ACARSHub.VDLM2.Port = port
	q := subscribe(t, c)
	first := sendUDP(t, core.HostPort("127.0.0.1", port), line(madeUpVDLM2, "FIRST")+line(madeUpACARS, "SECOND"), q.Messages)
	if got := core.GetAPMessageCommonFieldAsString(first.APMessage, "MessageText"); got != "FIRST" {
		t.Errorf("first = %q", got)
	}
	if got := nextText(t, q.Messages); got != "SECOND" {
		t.Errorf("second = %q", got)
	}
}

func TestTCPListenerTakesSeveralSenders(t *testing.T) {
	port := freePort(t, "tcp")
	var c config.Config
	c.ACARSProcessorSettings.ACARSHub.ACARS.Transport = core.TransportTCPListen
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
			if s, err = net.Dial("tcp", core.HostPort("127.0.0.1", port)); err == nil {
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
		if got := nextText(t, q.Messages); got != text {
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
		"listen without a port": {"", core.TransportUDPListen, 0, "Port"},
		"listen with a host":    {"0.0.0.0", core.TransportTCPListen, 0, "Port"},
		"listen":                {"", core.TransportUDPListen, 5550, ""},
		"connect":               {"a", core.TransportTCP, 0, ""},
		"unset":                 {"", "", 0, ""},
	} {
		for _, kind := range []string{"ACARS", "VDLM2"} {
			var s core.ACARSProcessorSettings
			conn := core.ACARSJSONConnection{Host: tc.host, Transport: tc.transport}
			if kind == "ACARS" {
				s.ACARSHub.ACARS = core.ACARSConnectionConfig{ACARSJSONConnection: conn, Port: tc.port}
			} else {
				s.ACARSHub.VDLM2 = core.VDLM2ConnectionConfig{ACARSJSONConnection: conn, Port: tc.port}
			}
			err := config.CheckSettings(s)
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
	listener := func() core.ACARSJSONConnection {
		return core.ACARSJSONConnection{Host: "127.0.0.1", Transport: core.TransportUDPListen}
	}
	var c config.Config
	c.ACARSProcessorSettings.Database.Enabled = true
	hub := &c.ACARSProcessorSettings.ACARSHub
	hub.ACARS = core.ACARSConnectionConfig{ACARSJSONConnection: listener(), Port: acars}
	hub.Additional = []core.AdditionalConnectionConfig{
		{Tag: "IMSL", ACARSJSONConnection: listener(), Port: imsl},
		{Tag: "IRDM", ACARSJSONConnection: listener(), Port: irdm},
	}
	q := subscribe(t, c)
	field := core.ACARSProcessorPrefix + "SourceTag"
	spoofed := `{"label":"H1","text":"MADE UP","SourceTag":"SPOOF","source_tag":"SPOOF"}`
	// The ACARS connection's messages have no such field.
	for port, want := range map[int]any{acars: nil, imsl: "IMSL", irdm: "IRDM"} {
		got := sendUDP(t, core.HostPort("127.0.0.1", port), spoofed, q.Messages)
		if got.APMessage[field] != want {
			t.Errorf("tag = %v, want %v", got.APMessage[field], want)
		}
		saved, err := app.LoadSaved(got.Message.Row().Ref)
		if err != nil {
			t.Fatal(err)
		}
		if saved.APMessage[field] != want {
			t.Errorf("saved tag = %v, want %v", saved.APMessage[field], want)
		}
		// Datagrams sent again while the listener started.
		for len(q.Messages) > 0 {
			<-q.Messages
		}
	}
}

func TestAdditionalConnectionsAreChecked(t *testing.T) {
	for name, tc := range map[string]struct {
		connection core.AdditionalConnectionConfig
		want       string
	}{
		"complete":   {core.AdditionalConnectionConfig{Tag: "IMSL", ACARSJSONConnection: core.ACARSJSONConnection{Host: "a"}, Port: 15557}, ""},
		"listener":   {core.AdditionalConnectionConfig{Tag: "IMSL", ACARSJSONConnection: core.ACARSJSONConnection{Transport: core.TransportUDPListen}, Port: 5557}, ""},
		"no tag":     {core.AdditionalConnectionConfig{ACARSJSONConnection: core.ACARSJSONConnection{Host: "a"}, Port: 15557}, "Tag"},
		"no port":    {core.AdditionalConnectionConfig{Tag: "IMSL", ACARSJSONConnection: core.ACARSJSONConnection{Host: "a"}}, "Port"},
		"no host":    {core.AdditionalConnectionConfig{Tag: "IMSL", Port: 15557}, "Host"},
		"port range": {core.AdditionalConnectionConfig{Tag: "IMSL", ACARSJSONConnection: core.ACARSJSONConnection{Host: "a"}, Port: 70000}, "Port"},
		"transport":  {core.AdditionalConnectionConfig{Tag: "IMSL", ACARSJSONConnection: core.ACARSJSONConnection{Host: "a", Transport: "zmq"}, Port: 1}, "Transport"},
	} {
		var s core.ACARSProcessorSettings
		s.ACARSHub.Additional = []core.AdditionalConnectionConfig{tc.connection}
		err := config.CheckSettings(s)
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
		_, _ = app.ServeSenders(ctx, "acars", l, func(b []byte) { got <- string(b) })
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
	old := app.MaxSenders
	t.Cleanup(func() { app.MaxSenders = old })
	app.MaxSenders = 2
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
	old := app.SenderIdleTimeout
	t.Cleanup(func() { app.SenderIdleTimeout = old })
	app.SenderIdleTimeout = time.Second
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
		for _, transport := range []string{core.TransportTCPListen, core.TransportUDPListen} {
			var s core.ACARSProcessorSettings
			s.ACARSHub.ACARS = core.ACARSConnectionConfig{ACARSJSONConnection: core.ACARSJSONConnection{Host: host, Transport: transport}, Port: 5550}
			err := config.CheckSettings(s)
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
	connection := func(host, transport string) core.ACARSJSONConnection {
		return core.ACARSJSONConnection{Host: host, Transport: transport}
	}
	for name, tc := range map[string]struct {
		a, b core.ACARSJSONConnection
		port int
		ok   bool
	}{
		"same":                 {connection("", core.TransportUDPListen), connection("", core.TransportUDPListen), 5550, false},
		"every address":        {connection("", core.TransportTCPListen), connection("127.0.0.1", core.TransportTCPListen), 5550, false},
		"wildcard":             {connection("0.0.0.0", core.TransportTCPListen), connection("::", core.TransportTCPListen), 5550, false},
		"localhost":            {connection("localhost", core.TransportUDPListen), connection("127.0.0.1", core.TransportUDPListen), 5550, false},
		"another port":         {connection("", core.TransportUDPListen), connection("", core.TransportUDPListen), 5551, true},
		"another transport":    {connection("", core.TransportUDPListen), connection("", core.TransportTCPListen), 5550, true},
		"another address":      {connection("127.0.0.1", core.TransportTCPListen), connection("192.0.2.1", core.TransportTCPListen), 5550, true},
		"connecting, not both": {connection("a", core.TransportTCP), connection("a", core.TransportTCP), 5550, true},
	} {
		var s core.ACARSProcessorSettings
		s.ACARSHub.ACARS = core.ACARSConnectionConfig{ACARSJSONConnection: tc.a, Port: 5550}
		s.ACARSHub.Additional = []core.AdditionalConnectionConfig{{Tag: "IMSL", ACARSJSONConnection: tc.b, Port: tc.port}}
		err := config.CheckSettings(s)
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
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	logs := testutil.CaptureLogs(t)
	q := app.NewMessageQueue(5)
	for range 2 {
		app.Ingest("MADEUPTAG", "MADEUPTAG", []byte(strings.TrimSpace(line(madeUpVDLM2, "TEXT"))), q, q.Add)
	}
	if got := strings.Count(logs.String(), "SourceTag"); got != 1 {
		t.Errorf("%d warnings, want 1:\n%s", got, logs.String())
	}
	if len(q.Messages) != 2 {
		t.Errorf("%d messages, want both kept", len(q.Messages))
	}
}

// Health and counters are kept under a feed's name, so two feeds can't share one.
func TestFeedTagsAreUnique(t *testing.T) {
	connection := func(tag string) core.AdditionalConnectionConfig {
		return core.AdditionalConnectionConfig{Tag: tag, ACARSJSONConnection: core.ACARSJSONConnection{Host: "a"}, Port: 15557}
	}
	for _, tags := range [][]string{{"IMSL", "IMSL"}, {"IMSL", "imsl"}, {"acars"}, {"VDLM2"}} {
		var s core.ACARSProcessorSettings
		for _, tag := range tags {
			s.ACARSHub.Additional = append(s.ACARSHub.Additional, connection(tag))
		}
		if err := config.CheckSettings(s); err == nil || !strings.Contains(err.Error(), ".Tag ") {
			t.Errorf("tags %v: %v, want an error about Tag", tags, err)
		}
	}
}

// The check of the config already says that no source is set.
func TestNoSourceIsNotReportedAgain(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	logs := testutil.CaptureLogs(t)
	app.SubscribeToACARSHub(t.Context(), nil)
	if strings.Contains(logs.String(), "level=warning") {
		t.Error(logs.String())
	}
}

// pipeListener hands out the far ends of the pipes that connect makes, so that no
// network is needed.
type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case <-l.done:
		return nil, net.ErrClosed
	case conn := <-l.conns:
		return conn, nil
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{} }

func (l *pipeListener) connect() net.Conn {
	near, far := net.Pipe()
	l.conns <- far
	return near
}

// Whoever reaches the port could write to the log without end by connecting. The
// first connection is always told, so that an owner sees a station connect.
func TestSendersAreLoggedOnceAMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		testutil.ResetStats(t)
		logs := captureLog(t)
		l := &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
		ctx, stop := context.WithCancel(t.Context())
		served := make(chan struct{})
		go func() {
			defer close(served)
			_, _ = app.ServeSenders(ctx, "made up", l, func([]byte) {})
		}()
		check := func(when string, connected, failed, refused int) {
			t.Helper()
			synctest.Wait()
			for text, want := range map[string]int{"made up sender": connected, "made up connection from": failed, "refusing": refused} {
				if got := logs.Count(text); got != want {
					t.Errorf("%s: %d lines with %q, want %d", when, got, text, want)
				}
			}
		}
		// Reading from a pipe that was closed fails, as a connection that is reset.
		for range 100 {
			_ = l.connect().Close()
			synctest.Wait()
		}
		check("100 connections", 1, 1, 0)
		// All places taken but one, which is taken and freed again.
		for range app.MaxSenders - 1 {
			l.connect()
		}
		for range 100 {
			last := l.connect()
			_ = l.connect().Close()
			synctest.Wait()
			_ = last.Close()
			synctest.Wait()
		}
		check("refusing", 1, 1, 1)
		time.Sleep(time.Minute)
		_ = l.connect().Close()
		check("a minute later", 2, 2, 1)
		if logs.Count("(232 connections so far)") != 1 {
			t.Errorf("logged %q, want the count of connections", logs.messages)
		}
		stop()
		<-served
	})
}

// madeUpPackets is a UDP socket whose datagrams the test hands over, so that none
// is lost before the program reads it.
type madeUpPackets struct {
	net.PacketConn
	datagrams chan string
	done      chan struct{}
	once      sync.Once
}

func (c *madeUpPackets) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case <-c.done:
		return 0, nil, net.ErrClosed
	case datagram := <-c.datagrams:
		return copy(b, datagram), &net.UDPAddr{}, nil
	}
}

func (c *madeUpPackets) LocalAddr() net.Addr { return &net.UDPAddr{} }

func (c *madeUpPackets) Close() error {
	c.once.Do(func() { close(c.done) })
	return nil
}

// While a save was slow nothing read the socket, and the system dropped what came
// without a word. Some of it waits now, by number and by size, and the rest is
// counted: what was handled and what was dropped are together what was sent.
func TestDatagramsWaitWhileSavingIsSlow(t *testing.T) {
	for name, c := range map[string]struct{ sent, bytes, most int }{
		"many":  {5000, 100, 4096},
		"large": {1000, 60000, (16 << 20) / 60000},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.ResetStats(t)
			logs := captureLog(t)
			conn := &madeUpPackets{datagrams: make(chan string), done: make(chan struct{})}
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			saved, served := make(chan struct{}), make(chan struct{})
			var handled []int
			go func() {
				defer close(served)
				_, _ = app.ServeDatagrams(ctx, "made up", conn, func(line []byte) {
					<-saved
					number, _, _ := strings.Cut(string(line), " ")
					n, err := strconv.Atoi(number)
					if err != nil {
						t.Error(err)
					}
					handled = append(handled, n)
				})
			}()
			for i := range c.sent {
				conn.datagrams <- strconv.Itoa(i) + " " + strings.Repeat("A", c.bytes-10)
			}
			// What waits is handled before the source has ended.
			stop()
			close(saved)
			<-served
			dropped := int(app.DroppedMessages.Total())
			if len(handled)+dropped != c.sent || !slices.IsSorted(handled) {
				t.Errorf("%d handled, in order %t, and %d dropped of %d", len(handled), slices.IsSorted(handled), dropped, c.sent)
			}
			if len(handled) < c.most || len(handled) > c.most+2 {
				t.Errorf("%d waited, want %d", len(handled), c.most)
			}
			if logs.Count("faster than they can be saved") != 1 {
				t.Errorf("logged %q", logs.messages)
			}
		})
	}
}

// Another program had the port, so nothing could arrive, and /healthz said ok. A
// listener that is bound and hears nothing is healthy: nights are quiet.
func TestAListenerWithoutItsPortIsUnhealthy(t *testing.T) {
	taken, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	var c config.Config
	feed := &c.ACARSProcessorSettings.ACARSHub.ACARS
	feed.Transport, feed.Host, feed.Port = core.TransportUDPListen, "127.0.0.1", taken.LocalAddr().(*net.UDPAddr).Port
	testutil.UseConfig(t, c)
	testutil.ResetStats(t)
	synctest.Test(t, func(t *testing.T) {
		logs := captureLog(t)
		health := func(when string, want int) {
			t.Helper()
			w := httptest.NewRecorder()
			app.ServeHealth(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
			if w.Code != want {
				t.Errorf("%s: healthz answers %d, want %d", when, w.Code, want)
			}
		}
		q := app.NewMessageQueue(1)
		ctx, stop := context.WithCancel(t.Context())
		app.SubscribeToACARSHub(ctx, q)
		time.Sleep(2 * time.Minute)
		health("2 minutes without the port", http.StatusOK)
		time.Sleep(time.Second)
		health("after that", http.StatusServiceUnavailable)
		if logs.Count("stopped listening, trying again") == 0 {
			t.Errorf("logged %q", logs.messages)
		}
		stop()
		q.Running.Wait()

		app.SourceListening("acars")
		time.Sleep(24 * time.Hour)
		health("a day without a message", http.StatusOK)
	})
}
