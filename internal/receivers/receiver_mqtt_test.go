package receivers_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"golang.org/x/net/websocket"
)

func TestMQTTReceiver(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	b := testutil.NewFakeBroker(t)
	m := receivers.MQTTReceiver{Broker: b.Address, Username: "made-up", Password: "made-up", TopicPrefix: "test", QoS: 1}
	state := core.NewStore()
	for range 2 {
		if err := testutil.Send(m, state, testutil.ReceivedMessage()); err != nil {
			t.Fatal(err)
		}
	}
	connect := <-b.Connects
	if connect != (testutil.BrokerConnect{Username: "made-up", Password: "made-up", WillTopic: "test/status", WillMessage: "offline", WillRetain: true}) {
		t.Errorf("connect = %+v", connect)
	}
	if online := b.Next(t, "test/status"); string(online.Payload) != "online" || !online.Retain {
		t.Errorf("status = %q", online.Payload)
	}
	for range 2 {
		message := b.Next(t, "test/message")
		var got core.APMessage
		if err := json.Unmarshal(message.Payload, &got); err != nil || got[core.ACARSProcessorPrefix+"TailCode"] != "N00001" {
			t.Errorf("%v: %s", err, message.Payload)
		}
		if message.Retain || message.QoS != 1 {
			t.Errorf("retain %t, QoS %d", message.Retain, message.QoS)
		}
	}
	state.Close()
	if offline := b.Next(t, "test/status"); string(offline.Payload) != "offline" {
		t.Errorf("status at the end = %q", offline.Payload)
	}
	if n := len(b.Connects); n != 0 {
		t.Errorf("%d further connections, want one for both messages", n)
	}
}

// The entity is announced on connecting, and again when Home Assistant starts.
func TestMQTTHomeAssistant(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	b := testutil.NewFakeBroker(t)
	state := core.NewStore()
	t.Cleanup(state.Close)
	if err := testutil.Send(receivers.MQTTReceiver{Broker: b.Address, TopicPrefix: "a/b", HomeAssistant: true}, state, testutil.ReceivedMessage()); err != nil {
		t.Fatal(err)
	}
	if topic := <-b.Subscribed; topic != "homeassistant/status" {
		t.Errorf("subscribed to %s", topic)
	}
	discovery := func() {
		t.Helper()
		p := b.Next(t, "homeassistant/event/a_b/config")
		var got map[string]any
		if err := json.Unmarshal(p.Payload, &got); err != nil || got["state_topic"] != "a/b/message" || got["unique_id"] != "a_b_message" {
			t.Errorf("%v: %s", err, p.Payload)
		}
		b.Next(t, "a/b/status")
	}
	discovery()
	b.Next(t, "a/b/message")
	b.Say("homeassistant/status", "online")
	discovery()
}

// A lost connection is made again without a message to send, and announced.
func TestMQTTReconnect(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	b := testutil.NewFakeBroker(t)
	state := core.NewStore()
	t.Cleanup(state.Close)
	m := receivers.MQTTReceiver{Broker: b.Address, TopicPrefix: "test", HomeAssistant: true}
	if err := testutil.Send(m, state, testutil.ReceivedMessage()); err != nil {
		t.Fatal(err)
	}
	b.Next(t, "homeassistant/event/test/config")
	b.Next(t, "test/status")
	b.Next(t, "test/message")
	<-b.Subscribed
	_ = b.Latest().Close()
	b.Next(t, "homeassistant/event/test/config")
	b.Next(t, "test/status")
	select {
	case <-b.Subscribed:
	case <-time.After(5 * time.Second):
		t.Fatal("not subscribed again")
	}
	if err := testutil.Send(m, state, testutil.ReceivedMessage()); err != nil {
		t.Fatal(err)
	}
	b.Next(t, "test/message")
}

// With QoS 1 a message the broker did not acknowledge is worth another try: the
// setting asks for at least once, so a second copy is allowed.
func TestMQTTUnacknowledgedIsTriedAgain(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	b := testutil.NewFakeBroker(t)
	state := core.NewStore()
	t.Cleanup(state.Close)
	m := receivers.MQTTReceiver{Broker: b.Address, TopicPrefix: "test", QoS: 1}
	if err := testutil.Send(m, state, testutil.ReceivedMessage()); err != nil {
		t.Fatal(err)
	}
	b.Next(t, "test/status")
	b.Next(t, "test/message")
	b.Silent.Store(true)
	sent := make(chan error, 1)
	go func() { sent <- testutil.Send(m, state, testutil.ReceivedMessage()) }()
	b.Next(t, "test/message")
	_ = b.Latest().Close()
	err := <-sent
	if _, retry := core.ShouldRetry(err, false); err == nil || !retry {
		t.Errorf("error %v, want one to try again", err)
	}
	b.Silent.Store(false)
}

// Without a broker the send fails after its tries, and says why without the
// password.
func TestMQTTBrokerDown(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	address := strings.TrimPrefix(testutil.DownURL(t), "http://")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	t.Cleanup(core.SetShutdown(ctx))
	state := core.NewStore()
	t.Cleanup(state.Close)
	err := testutil.Send(receivers.MQTTReceiver{Broker: "mqtt://" + address, Username: "made-up", Password: "made-up-password"}, state, testutil.ReceivedMessage())
	if err == nil || strings.Contains(err.Error(), "made-up-password") {
		t.Errorf("%v", err)
	}
}

func TestMQTTChecks(t *testing.T) {
	for broker, problems := range map[string]int{
		"mqtt://broker:1883": 0, "wss://broker/mqtt": 0, "broker:1883": 1, "mqtt://broker": 1, "http://broker:1": 1,
	} {
		if got := (receivers.MQTTReceiver{Broker: broker}).Info().Problems; len(got) != problems {
			t.Errorf("%s: %v", broker, got)
		}
	}
	if got := (receivers.MQTTReceiver{TopicPrefix: "a/#", QoS: 3, Password: "made-up"}).Info().Problems; len(got) != 3 {
		t.Error(got)
	}
}

// A broker address with a user name or password in it is refused.
func TestMQTTBrokerUserInfo(t *testing.T) {
	for _, broker := range []string{"mqtt://made-up:made-up-password@broker:1883", "wss://made-up@broker/mqtt"} {
		got := (receivers.MQTTReceiver{Broker: broker}).Info().Problems
		if len(got) != 1 || !strings.Contains(got[0].Error(), "Username and Password") || strings.Contains(got[0].Error(), "made-up-password") {
			t.Errorf("%s: %v", broker, got)
		}
	}
}

// recordingConn is a connection that notes its write deadline and whether it
// was closed.
type recordingConn struct {
	net.Conn
	deadline time.Time
	closed   bool
	fail     error
	// The other end closed it during the write.
	gone bool
}

func (c *recordingConn) SetWriteDeadline(t time.Time) error {
	c.deadline = t
	if c.gone && t.IsZero() {
		return net.ErrClosed
	}
	return nil
}
func (c *recordingConn) Write(b []byte) (int, error) { return len(b), c.fail }
func (c *recordingConn) Close() error                { c.closed = true; return nil }

// The write deadline does not outlive the write, and a write that fails, which
// may have left half a packet, ends the connection.
func TestMQTTWriteDeadline(t *testing.T) {
	c := &recordingConn{}
	if _, err := (receivers.DeadlineConn{Conn: c}).Write([]byte("x")); err != nil || !c.deadline.IsZero() || c.closed {
		t.Errorf("%v, deadline %s, closed %t", err, c.deadline, c.closed)
	}
	// A broker closes the connection at once when it has read a goodbye. What was
	// written is written.
	c.gone = true
	if n, err := (receivers.DeadlineConn{Conn: c}).Write([]byte("x")); err != nil || n != 1 {
		t.Errorf("a write that worked gives %d bytes and %v", n, err)
	}
	c.fail = os.ErrDeadlineExceeded
	if _, err := (receivers.DeadlineConn{Conn: c}).Write([]byte("x")); err == nil || !c.closed {
		t.Errorf("%v, closed %t", err, c.closed)
	}
}

// A websocket broker that takes the connection and then says nothing does not
// hold up a stop.
func TestMQTTSilentWebsocket(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	var listen net.ListenConfig
	listener, err := listen.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan net.Conn, 10)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			accepted <- conn
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
		for len(accepted) > 0 {
			_ = (<-accepted).Close()
		}
	})
	for _, scheme := range []string{"ws://", "wss://"} {
		client := receivers.NewMQTTClient(receivers.MQTTKey{Broker: scheme + listener.Addr().String() + "/mqtt", Prefix: "test"})
		if err := client.Start(); err != nil {
			t.Fatal(err)
		}
		// Into the handshake.
		time.Sleep(200 * time.Millisecond)
		closed := make(chan error, 1)
		go func() { closed <- client.Close() }()
		select {
		case err := <-closed:
			if err != nil {
				t.Errorf("%s: %v", scheme, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the stop hangs", scheme)
		}
	}
}

// A websocket broker is spoken to as any other.
func TestMQTTWebsocket(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	b := testutil.NewFakeBroker(t)
	bridge := httptest.NewServer(websocket.Server{Handler: func(ws *websocket.Conn) {
		ws.PayloadType = websocket.BinaryFrame
		var dialer net.Dialer
		conn, err := dialer.DialContext(context.Background(), "tcp", strings.TrimPrefix(b.Address, "mqtt://"))
		if err != nil {
			return
		}
		go func() { _, _ = io.Copy(ws, conn) }()
		_, _ = io.Copy(conn, ws)
		_ = conn.Close()
	}})
	t.Cleanup(bridge.Close)
	state := core.NewStore()
	if err := testutil.Send(receivers.MQTTReceiver{Broker: "ws" + strings.TrimPrefix(bridge.URL, "http") + "/mqtt", TopicPrefix: "test"}, state, testutil.ReceivedMessage()); err != nil {
		t.Fatal(err)
	}
	b.Next(t, "test/status")
	b.Next(t, "test/message")
	state.Close()
	b.Next(t, "test/status")
}

// A broker that drops each connection at once, as two clients with one ID make
// it do, is not connected to again every second.
func TestMQTTBacksOffFromShortConnections(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	old := receivers.MQTTRetryFirst
	t.Cleanup(func() { receivers.MQTTRetryFirst = old })
	receivers.MQTTRetryFirst = 20 * time.Millisecond
	b := testutil.NewFakeBroker(t)
	client := receivers.NewMQTTClient(receivers.MQTTKey{Broker: b.Address, Prefix: "test"})
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	connects := 0
	for end := time.After(time.Second); end != nil; {
		select {
		case <-b.Connects:
			connects++
			<-b.Published
			_ = b.Latest().Close()
		case <-end:
			end = nil
		}
	}
	if err := client.Close(); err != nil {
		t.Error(err)
	}
	// After waits of 20, 40, 80, 160 and 320ms: without them there are about 50.
	if connects < 2 || connects > 8 {
		t.Errorf("%d connections in a second", connects)
	}
}
