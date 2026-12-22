package main

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eclipse/paho.golang/packets"
)

// fakeBroker answers one MQTT 5 client and passes on what it was sent.
type fakeBroker struct {
	address    string
	connects   chan *packets.Connect
	published  chan *packets.Publish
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
		connects:   make(chan *packets.Connect, 10),
		published:  make(chan *packets.Publish, 100),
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

func (b *fakeBroker) write(conn net.Conn, p *packets.ControlPacket) {
	b.lock.Lock()
	defer b.lock.Unlock()
	_, _ = p.WriteTo(conn)
}

func (b *fakeBroker) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	for {
		p, err := packets.ReadPacket(conn)
		if err != nil {
			return
		}
		switch c := p.Content.(type) {
		case *packets.Connect:
			b.connects <- c
			b.write(conn, packets.NewControlPacket(packets.CONNACK))
		case *packets.Publish:
			b.published <- c
			if c.QoS == 1 {
				ack := packets.NewControlPacket(packets.PUBACK)
				ack.Content.(*packets.Puback).PacketID = c.PacketID
				b.write(conn, ack)
			}
		case *packets.Subscribe:
			ack := packets.NewControlPacket(packets.SUBACK)
			suback := ack.Content.(*packets.Suback)
			suback.PacketID, suback.Reasons = c.PacketID, []byte{0}
			b.write(conn, ack)
			b.subscribed <- c.Subscriptions[0].Topic
		case *packets.Pingreq:
			b.write(conn, packets.NewControlPacket(packets.PINGRESP))
		case *packets.Disconnect:
			return
		}
	}
}

func (b *fakeBroker) say(topic, payload string) {
	p := packets.NewControlPacket(packets.PUBLISH)
	publish := p.Content.(*packets.Publish)
	publish.Topic, publish.Payload = topic, []byte(payload)
	b.lock.Lock()
	conn := b.conns[0]
	b.lock.Unlock()
	b.write(conn, p)
}

// next is the next publication, which must be on topic.
func (b *fakeBroker) next(t *testing.T, topic string) *packets.Publish {
	t.Helper()
	select {
	case p := <-b.published:
		if p.Topic != topic {
			t.Fatalf("published to %s, want %s", p.Topic, topic)
		}
		return p
	case <-time.After(5 * time.Second):
		t.Fatalf("nothing published to %s", topic)
		return nil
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
	if connect.Username != "made-up" || connect.WillTopic != "test/status" ||
		string(connect.WillMessage) != "offline" || !connect.WillRetain {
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
	err := send(MQTTReceiver{Broker: "mqtt://" + address, Password: "made-up-password"}, state, receivedMessage())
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
	if got := (MQTTReceiver{TopicPrefix: "a/#", QoS: 3}).info().problems; len(got) != 2 {
		t.Error(got)
	}
}
