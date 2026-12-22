package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// The MQTT 3.1.1 packet types the fake broker knows.
const (
	mqttConnect    = 1
	mqttPublish    = 3
	mqttSubscribe  = 8
	mqttPingReq    = 12
	mqttDisconnect = 14
)

type brokerConnect struct {
	username, password, willTopic, willMessage string
	willRetain                                 bool
}

type brokerPublish struct {
	Topic   string
	Payload []byte
	QoS     byte
	Retain  bool
}

// fakeBroker answers MQTT 3.1.1 clients and passes on what it was sent.
type fakeBroker struct {
	address    string
	connects   chan brokerConnect
	published  chan brokerPublish
	subscribed chan string
	lock       sync.Mutex // the writes and conns
	conns      []net.Conn
}

func newFakeBroker(t *testing.T) *fakeBroker {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &fakeBroker{
		address:    "mqtt://" + listener.Addr().String(),
		connects:   make(chan brokerConnect, 10),
		published:  make(chan brokerPublish, 100),
		subscribed: make(chan string, 10),
	}
	var running sync.WaitGroup
	running.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			b.lock.Lock()
			b.conns = append(b.conns, conn)
			b.lock.Unlock()
			running.Go(func() { b.serve(conn) })
		}
	})
	t.Cleanup(func() {
		_ = listener.Close()
		b.lock.Lock()
		for _, c := range b.conns {
			_ = c.Close()
		}
		b.lock.Unlock()
		running.Wait()
	})
	return b
}

func (b *fakeBroker) write(conn net.Conn, p ...byte) {
	b.lock.Lock()
	defer b.lock.Unlock()
	_, _ = conn.Write(p)
}

// latest is the connection made last.
func (b *fakeBroker) latest() net.Conn {
	b.lock.Lock()
	defer b.lock.Unlock()
	return b.conns[len(b.conns)-1]
}

// field takes a length-prefixed field off the front of body.
func field(body *[]byte) string {
	n := int(binary.BigEndian.Uint16(*body))
	f := string((*body)[2 : 2+n])
	*body = (*body)[2+n:]
	return f
}

func (b *fakeBroker) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	for {
		header, err := r.ReadByte()
		if err != nil {
			return
		}
		// MQTT writes the length as Go writes an unsigned varint.
		length, err := binary.ReadUvarint(r)
		if err != nil {
			return
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(r, body); err != nil {
			return
		}
		switch header >> 4 {
		case mqttConnect:
			field(&body) // the protocol's name
			flags := body[1]
			body = body[4:]
			field(&body) // the client ID
			c := brokerConnect{willRetain: flags&0x20 != 0}
			if flags&0x04 != 0 {
				c.willTopic, c.willMessage = field(&body), field(&body)
			}
			if flags&0x80 != 0 {
				c.username = field(&body)
			}
			if flags&0x40 != 0 {
				c.password = field(&body)
			}
			b.connects <- c
			b.write(conn, 0x20, 2, 0, 0)
		case mqttPublish:
			p := brokerPublish{QoS: header >> 1 & 3, Retain: header&1 != 0, Topic: field(&body)}
			if p.QoS == 1 {
				id := body[:2]
				body = body[2:]
				b.write(conn, 0x40, 2, id[0], id[1])
			}
			p.Payload = body
			b.published <- p
		case mqttSubscribe:
			id := body[:2]
			body = body[2:]
			topic := field(&body)
			b.write(conn, 0x90, 3, id[0], id[1], 0)
			b.subscribed <- topic
		case mqttPingReq:
			b.write(conn, 0xd0, 0)
		case mqttDisconnect:
			return
		}
	}
}

// say publishes to the client, at QoS 0 and in under 128 bytes.
func (b *fakeBroker) say(topic, payload string) {
	p := []byte{0x30, byte(2 + len(topic) + len(payload)), 0, byte(len(topic))}
	b.write(b.latest(), append(append(p, topic...), payload...)...)
}

// next is the next publication, which must be on topic.
func (b *fakeBroker) next(t *testing.T, topic string) brokerPublish {
	t.Helper()
	select {
	case p := <-b.published:
		if p.Topic != topic {
			t.Fatalf("published to %s, want %s", p.Topic, topic)
		}
		return p
	case <-time.After(5 * time.Second):
		t.Fatalf("nothing published to %s", topic)
		return brokerPublish{}
	}
}

func TestMQTTReceiver(t *testing.T) {
	useConfig(t, Config{})
	b := newFakeBroker(t)
	m := MQTTReceiver{Broker: b.address, Username: "made-up", Password: "made-up", TopicPrefix: "test", QoS: 1}
	state := newStore()
	for range 2 {
		if err := send(m, state, receivedMessage()); err != nil {
			t.Fatal(err)
		}
	}
	connect := <-b.connects
	if connect != (brokerConnect{"made-up", "made-up", "test/status", "offline", true}) {
		t.Errorf("connect = %+v", connect)
	}
	if online := b.next(t, "test/status"); string(online.Payload) != "online" || !online.Retain {
		t.Errorf("status = %q", online.Payload)
	}
	for range 2 {
		message := b.next(t, "test/message")
		var got APMessage
		if err := json.Unmarshal(message.Payload, &got); err != nil || got[ACARSProcessorPrefix+"TailCode"] != "N00001" {
			t.Errorf("%v: %s", err, message.Payload)
		}
		if message.Retain || message.QoS != 1 {
			t.Errorf("retain %t, QoS %d", message.Retain, message.QoS)
		}
	}
	state.close()
	if offline := b.next(t, "test/status"); string(offline.Payload) != "offline" {
		t.Errorf("status at the end = %q", offline.Payload)
	}
	if n := len(b.connects); n != 0 {
		t.Errorf("%d further connections, want one for both messages", n)
	}
}

// The entity is announced on connecting, and again when Home Assistant starts.
func TestMQTTHomeAssistant(t *testing.T) {
	useConfig(t, Config{})
	b := newFakeBroker(t)
	state := newStore()
	t.Cleanup(state.close)
	if err := send(MQTTReceiver{Broker: b.address, TopicPrefix: "a/b", HomeAssistant: true}, state, receivedMessage()); err != nil {
		t.Fatal(err)
	}
	if topic := <-b.subscribed; topic != "homeassistant/status" {
		t.Errorf("subscribed to %s", topic)
	}
	discovery := func() {
		t.Helper()
		p := b.next(t, "homeassistant/event/a_b/config")
		var got map[string]any
		if err := json.Unmarshal(p.Payload, &got); err != nil || got["state_topic"] != "a/b/message" || got["unique_id"] != "a_b_message" {
			t.Errorf("%v: %s", err, p.Payload)
		}
		b.next(t, "a/b/status")
	}
	discovery()
	b.next(t, "a/b/message")
	b.say("homeassistant/status", "online")
	discovery()
}

// A lost connection is made again without a message to send, and announced.
func TestMQTTReconnect(t *testing.T) {
	useConfig(t, Config{})
	b := newFakeBroker(t)
	state := newStore()
	t.Cleanup(state.close)
	m := MQTTReceiver{Broker: b.address, TopicPrefix: "test", HomeAssistant: true}
	if err := send(m, state, receivedMessage()); err != nil {
		t.Fatal(err)
	}
	b.next(t, "homeassistant/event/test/config")
	b.next(t, "test/status")
	b.next(t, "test/message")
	<-b.subscribed
	_ = b.latest().Close()
	b.next(t, "homeassistant/event/test/config")
	b.next(t, "test/status")
	select {
	case <-b.subscribed:
	case <-time.After(5 * time.Second):
		t.Fatal("not subscribed again")
	}
	if err := send(m, state, receivedMessage()); err != nil {
		t.Fatal(err)
	}
	b.next(t, "test/message")
}

// Without a broker the send fails after its tries, and says why without the
// password.
func TestMQTTBrokerDown(t *testing.T) {
	useConfig(t, Config{})
	address := strings.TrimPrefix(downURL(t), "http://")
	old := shutdownContext
	t.Cleanup(func() { shutdownContext = old })
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	shutdownContext = ctx
	state := newStore()
	t.Cleanup(state.close)
	err := send(MQTTReceiver{Broker: "mqtt://" + address, Username: "made-up", Password: "made-up-password"}, state, receivedMessage())
	if err == nil || strings.Contains(err.Error(), "made-up-password") {
		t.Errorf("%v", err)
	}
}

func TestMQTTChecks(t *testing.T) {
	for broker, problems := range map[string]int{
		"mqtt://broker:1883": 0, "wss://broker/mqtt": 0, "broker:1883": 1, "mqtt://broker": 1, "http://broker:1": 1,
	} {
		if got := (MQTTReceiver{Broker: broker}).info().problems; len(got) != problems {
			t.Errorf("%s: %v", broker, got)
		}
	}
	if got := (MQTTReceiver{TopicPrefix: "a/#", QoS: 3, Password: "made-up"}).info().problems; len(got) != 3 {
		t.Error(got)
	}
}

// A broker address with a user name or password in it is refused.
func TestMQTTBrokerUserInfo(t *testing.T) {
	for _, broker := range []string{"mqtt://made-up:made-up-password@broker:1883", "wss://made-up@broker/mqtt"} {
		got := (MQTTReceiver{Broker: broker}).info().problems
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
}

func (c *recordingConn) SetWriteDeadline(t time.Time) error { c.deadline = t; return nil }
func (c *recordingConn) Write(b []byte) (int, error)        { return len(b), c.fail }
func (c *recordingConn) Close() error                       { c.closed = true; return nil }

// The write deadline does not outlive the write, and a write that fails, which
// may have left half a packet, ends the connection.
func TestMQTTWriteDeadline(t *testing.T) {
	c := &recordingConn{}
	if _, err := (deadlineConn{c}).Write([]byte("x")); err != nil || !c.deadline.IsZero() || c.closed {
		t.Errorf("%v, deadline %s, closed %t", err, c.deadline, c.closed)
	}
	c.fail = os.ErrDeadlineExceeded
	if _, err := (deadlineConn{c}).Write([]byte("x")); err == nil || !c.closed {
		t.Errorf("%v, closed %t", err, c.closed)
	}
}

// A websocket broker that takes the connection and then says nothing does not
// hold up a stop.
func TestMQTTSilentWebsocket(t *testing.T) {
	useConfig(t, Config{})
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
		client := newMQTTClient(mqttKey{broker: scheme + listener.Addr().String() + "/mqtt", prefix: "test"})
		if err := client.start(); err != nil {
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
	useConfig(t, Config{})
	b := newFakeBroker(t)
	bridge := httptest.NewServer(websocket.Server{Handler: func(ws *websocket.Conn) {
		ws.PayloadType = websocket.BinaryFrame
		var dialer net.Dialer
		conn, err := dialer.DialContext(context.Background(), "tcp", strings.TrimPrefix(b.address, "mqtt://"))
		if err != nil {
			return
		}
		go func() { _, _ = io.Copy(ws, conn) }()
		_, _ = io.Copy(conn, ws)
		_ = conn.Close()
	}})
	t.Cleanup(bridge.Close)
	state := newStore()
	if err := send(MQTTReceiver{Broker: "ws" + strings.TrimPrefix(bridge.URL, "http") + "/mqtt", TopicPrefix: "test"}, state, receivedMessage()); err != nil {
		t.Fatal(err)
	}
	b.next(t, "test/status")
	b.next(t, "test/message")
	state.close()
	b.next(t, "test/status")
}

// A broker that drops each connection at once, as two clients with one ID make
// it do, is not connected to again every second.
func TestMQTTBacksOffFromShortConnections(t *testing.T) {
	useConfig(t, Config{})
	old := mqttRetryFirst
	t.Cleanup(func() { mqttRetryFirst = old })
	mqttRetryFirst = 20 * time.Millisecond
	b := newFakeBroker(t)
	client := newMQTTClient(mqttKey{broker: b.address, prefix: "test"})
	if err := client.start(); err != nil {
		t.Fatal(err)
	}
	connects := 0
	for end := time.After(time.Second); end != nil; {
		select {
		case <-b.connects:
			connects++
			<-b.published
			_ = b.latest().Close()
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
